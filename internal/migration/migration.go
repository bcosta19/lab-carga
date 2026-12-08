// Package migration exports the whole lab state as a .tar.gz and imports it on
// another machine: Stage receives and validates the bundle while the panel runs,
// Confirm marks it for application, and ApplyPending swaps the data at the next
// startup, before the database is opened.
//
// On-disk protocol (all paths below are in dados/importacao/):
//
//	none -> staged -> confirmed -> applying -> applied -> completed
//	          ^                       |           |
//	          +----- rolling back <----+-- error --+
//	                 (staged + failed outcome)
//
// staged: pronto.json has Confirmed=false and names a validated staging-* dir.
// Confirm atomically replaces pronto.json with Confirmed=true. Stage refuses any
// journal; Cancel refuses a pending import that is confirmed or has a journal.
// applying: aplicando.json records Moves, Completed and Rollback=false; anterior-*
// receives the old live paths, and staging-* supplies their replacements.
// Preparation syncs the safety backup and staging tree before writing the journal.
// Each rename syncs both parent dirs before Completed is atomically persisted;
// recovery recognizes a rename not yet reflected in Completed by its endpoints.
// applied: Completed == len(Moves), but the journal and old data remain until the
// caller initializes the new lab. CompletePending writes successful ultima.json,
// removes pronto.json, removes aplicando.json, then removes staging-* (syncing the
// import directory between steps). anterior-* and the safety backup are retained.
// On failure, Rollback=true and Error are persisted before reversing Moves.
// Each reverse rename is durable before Completed decreases. Recovery resumes
// this direction, then writes pronto.json with Confirmed=false, failed ultima.json,
// and finally removes aplicando.json. The staged bundle can be retried or canceled.
// Cancel removes pronto.json before staging-*; an orphan staging-* after a crash
// is removed by the next Stage. JSON records use temporary-file + fsync + rename
// + directory fsync; ultima.json describes the last attempt, not an active state.
package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	_ "modernc.org/sqlite"
)

// FormatVersion is the bundle layout version written in manifesto.json.
const FormatVersion = 1

// PartDatabase names the database in the manifest sizes and in Sizes.
const PartDatabase = "banco"

// partProjects remains in v1 manifests for compatibility; only the database
// carries projects. The on-disk directory is a disposable Git cache.
const partProjects = "projetos"

// dirParts lists directory slots in v1 manifest order.
// envios and execucoes are optional (testParts). backups, runtime, trabalho,
// locks, logs, and interno.json belong to the machine and never travel.
var dirParts = []string{partProjects, "relatos", "artefatos", "envios", "execucoes"}

var testParts = map[string]bool{"envios": true, "execucoes": true}

// ErrInvalid marks a bundle that cannot be imported; the message explains why.
var ErrInvalid = errors.New("pacote inválido")

// ErrBusy means another import operation is in progress or already confirmed.
var ErrBusy = errors.New("outra importação está em andamento ou aguarda reinício")

// ErrNoPending means there is no staged import to confirm.
var ErrNoPending = errors.New("nenhuma importação preparada")

// Manifest describes a bundle; it is the first entry of the archive.
type Manifest struct {
	Format        int              `json:"formato"`
	Version       string           `json:"versao"`
	Commit        string           `json:"commit"`
	SchemaVersion int              `json:"versao_esquema"`
	CreatedAt     string           `json:"criado_em"`
	Host          string           `json:"origem"`
	IncludeTests  bool             `json:"incluir_testes"`
	Parts         []string         `json:"partes"`
	Sizes         map[string]int64 `json:"tamanhos"`
}

// Pending is a staged import (dados/importacao/pronto.json).
type Pending struct {
	Dir             string   `json:"diretorio"`
	Manifest        Manifest `json:"manifesto"`
	Users           int      `json:"usuarios"`
	Projects        int      `json:"projetos"`
	Runs            int      `json:"execucoes"`
	StagedAt        string   `json:"preparado_em"`
	Confirmed       bool     `json:"confirmado"`
	AllowLocalRepos bool     `json:"aceita_repos_locais,omitempty"`
}

// Outcome records the last application attempt (dados/importacao/ultima.json).
type Outcome struct {
	OK           bool     `json:"ok"`
	Error        string   `json:"erro,omitempty"`
	AppliedAt    string   `json:"aplicado_em"`
	Import       *Pending `json:"importacao,omitempty"`
	SafetyBackup string   `json:"backup_seguranca,omitempty"`
	PreviousDir  string   `json:"anterior,omitempty"`
}

func importDir(root string) string { return filepath.Join(root, "dados", "importacao") }

func pendingFile(root string) string { return filepath.Join(importDir(root), "pronto.json") }

func outcomeFile(root string) string { return filepath.Join(importDir(root), "ultima.json") }

func journalFile(root string) string { return filepath.Join(importDir(root), "aplicando.json") }

// Sizes returns bytes per part: the database (with its WAL) and each directory.
func Sizes(root string) map[string]int64 {
	dataDir := filepath.Join(root, "dados")
	sizes := map[string]int64{PartDatabase: fileSize(filepath.Join(dataDir, "lab.db")) + fileSize(filepath.Join(dataDir, "lab.db-wal"))}
	for _, part := range dirParts {
		if part == partProjects {
			sizes[part] = 0
			continue
		}
		sizes[part] = dirSize(filepath.Join(dataDir, part))
	}
	return sizes
}

func fileSize(file string) int64 {
	info, err := os.Stat(file)
	if err != nil {
		return 0
	}
	return info.Size()
}

// dirSize sums regular files; entries that vanish or cannot be read are skipped.
func dirSize(dir string) int64 {
	var total int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// PendingImport returns the staged import, or nil when there is none.
func PendingImport(root string) (*Pending, error) {
	var p Pending
	if ok, err := readJSON(pendingFile(root), &p); !ok || err != nil {
		return nil, err
	}
	if !validStagingDir(p.Dir) {
		return nil, invalid("diretório de importação inválido")
	}
	return &p, nil
}

// LastOutcome returns the result of the last application, or nil.
func LastOutcome(root string) (*Outcome, error) {
	var o Outcome
	if ok, err := readJSON(outcomeFile(root), &o); !ok || err != nil {
		return nil, err
	}
	return &o, nil
}

// Confirm marks the staged import to be applied at the next startup.
func Confirm(root string) error {
	if !stageMu.TryLock() {
		return ErrBusy
	}
	defer stageMu.Unlock()
	p, err := PendingImport(root)
	if err != nil {
		return err
	}
	if p == nil {
		return ErrNoPending
	}
	p.Confirmed = true
	return writeJSON(pendingFile(root), p)
}

func validStagingDir(dir string) bool {
	return filepath.Base(dir) == dir && strings.HasPrefix(dir, "staging-") && !strings.ContainsAny(dir, `/\`)
}

// CancelPending discards the staged import and its files.
func CancelPending(root string) error {
	if !stageMu.TryLock() {
		return ErrBusy
	}
	defer stageMu.Unlock()
	p, err := PendingImport(root)
	if err != nil || p == nil {
		return err
	}
	if p.Confirmed || exists(journalFile(root)) {
		return ErrBusy
	}
	if err := os.Remove(pendingFile(root)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.RemoveAll(filepath.Join(importDir(root), p.Dir))
}

func readJSON(file string, v any) (bool, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("%s: %w", filepath.Base(file), err)
	}
	return true, nil
}

// writeJSON replaces file atomically (temporary file + rename).
func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return durableRename(tmp.Name(), file)
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func durableRename(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(to)); err != nil {
		return err
	}
	if filepath.Dir(from) != filepath.Dir(to) {
		return syncDir(filepath.Dir(from))
	}
	return nil
}

func openDB(file, mode string) (*sql.DB, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs}
	q := u.Query()
	q.Set("mode", mode)
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "trusted_schema(0)")
	u.RawQuery = q.Encode()
	return sql.Open("sqlite", u.String())
}

// schemaVersion reads the golang-migrate version, falling back to PRAGMA user_version
// for databases from before golang-migrate.
func schemaVersion(ctx context.Context, db *sql.DB) (int, error) {
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name='schema_migrations' AND type='table'").Scan(&tables); err != nil {
		return 0, invalid("não foi possível ler o esquema: %v", err)
	}
	var version int
	if tables == 0 {
		if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return 0, invalid("versão legada ilegível: %v", err)
		}
	} else {
		var count int
		var dirty bool
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil || count != 1 {
			return 0, invalid("registro de versão do esquema inválido")
		}
		if err := db.QueryRowContext(ctx, "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil {
			return 0, invalid("versão do esquema ilegível: %v", err)
		}
		if dirty {
			return 0, invalid("o banco ficou no meio de uma migração (versão %d)", version)
		}
	}
	if version < 1 {
		return 0, invalid("banco sem versão de esquema reconhecida")
	}
	return version, nil
}

// lockPanel takes dados/painel.lock, failing while the panel runs.
func lockPanel(root string) (func(), error) {
	dir := filepath.Join(root, "dados")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "painel.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("painel em execução: importe pela página Servidor ou pare o painel antes (%w)", err)
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}
