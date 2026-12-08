package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/database"
	"github.com/bcosta19/lab-carga/internal/lab"
)

type move struct {
	From string `json:"origem"`
	To   string `json:"destino"`
}

// Each rename and its directory metadata are durable before Completed advances.
// A crash between rename and progress persistence is recognized by its endpoints.
// The journal remains until the new lab has initialized successfully.
type journal struct {
	Import       Pending `json:"importacao"`
	Previous     string  `json:"anterior"`
	SafetyBackup string  `json:"backup_seguranca"`
	Moves        []move  `json:"trocas"`
	Completed    int     `json:"concluidas"`
	Rollback     bool    `json:"reverter"`
	SafeTree     bool    `json:"arvore_saneada,omitempty"`
	Error        string  `json:"erro,omitempty"`
}

// ApplyPending must run with painel.lock held and before opening the live DB.
// CompletePending commits the import only after lab initialization succeeds.
func ApplyPending(ctx context.Context, root string) (*Outcome, error) {
	stageMu.Lock()
	defer stageMu.Unlock()
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root = absolute
	j := &journal{}
	resumed, err := readJSON(journalFile(root), j)
	if err != nil {
		return nil, err
	}
	if !resumed {
		p, err := PendingImport(root)
		if err != nil || p == nil || !p.Confirmed {
			return nil, err
		}
		j, err = prepare(ctx, root, p)
		if err != nil {
			if exists(journalFile(root)) {
				return nil, err
			}
			return failedPreparation(root, p, err)
		}
	}
	if err := validateJournal(j); err != nil {
		return nil, err
	}
	unlock, err := database.LockState(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if j.Rollback {
		return rollback(root, j)
	}
	if resumed && !j.SafeTree {
		err = sanitizeResumedImport(ctx, root, j)
		if err == nil {
			j.SafeTree = true
			if err := writeJSON(journalFile(root), j); err != nil {
				return nil, err
			}
		}
	}
	if err == nil {
		err = swap(root, j)
	}
	if err != nil {
		// Never open a partially replaced database. Persist the direction of
		// recovery first; even an interrupted rollback resumes on next startup.
		j.Rollback, j.Error = true, err.Error()
		if saveErr := writeJSON(journalFile(root), j); saveErr != nil {
			return nil, errors.Join(err, saveErr)
		}
		return rollback(root, j)
	}
	return journalOutcome(root, j, true), nil
}

func failedPreparation(root string, p *Pending, cause error) (*Outcome, error) {
	p.Confirmed = false
	if err := writeJSON(pendingFile(root), p); err != nil {
		return nil, errors.Join(cause, err)
	}
	o := &Outcome{Error: cause.Error(), AppliedAt: time.Now().UTC().Format(time.RFC3339), Import: p}
	if err := writeJSON(outcomeFile(root), o); err != nil {
		return nil, errors.Join(cause, err)
	}
	log.Printf("importação não aplicada; dados atuais preservados: %v", cause)
	return o, nil
}

func prepare(ctx context.Context, root string, p *Pending) (*journal, error) {
	unlock, err := database.LockState(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dataDir := filepath.Join(root, "dados")
	staging := filepath.Join(importDir(root), p.Dir)
	stagedDB := filepath.Join(staging, "lab.db")
	checked := *p
	if err := inspectDB(ctx, stagedDB, &checked); err != nil {
		return nil, err
	}
	*p = checked
	now := time.Now().UTC()
	ts := now.Format("20060102-150405")
	previous, err := os.MkdirTemp(importDir(root), "anterior-"+ts+"-")
	if err != nil {
		return nil, err
	}
	j := &journal{Import: *p, Previous: filepath.Base(previous), SafeTree: true}
	for _, part := range dirParts {
		if err := os.MkdirAll(filepath.Join(staging, part), 0o755); err != nil {
			return nil, err
		}
	}
	if err := rebuildProjectDirs(ctx, stagedDB, filepath.Join(staging, partProjects)); err != nil {
		return nil, err
	}
	if p.Manifest.Sizes != nil {
		p.Manifest.Sizes[partProjects] = 0
	}
	current := filepath.Join(dataDir, "lab.db")
	if exists(current) {
		free, err := availableSpace(dataDir)
		if err != nil {
			return nil, err
		}
		if fileSize(current)+fileSize(current+"-wal") > free {
			return nil, errors.New("espaço em disco insuficiente para o backup de segurança antes de importar")
		}
		dir := filepath.Join(dataDir, "backups")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		file, err := os.CreateTemp(dir, "antes-de-importar-"+ts+"-*.db")
		if err != nil {
			return nil, err
		}
		j.SafetyBackup = file.Name()
		if err := file.Close(); err != nil {
			return nil, err
		}
		if err := os.Remove(j.SafetyBackup); err != nil {
			return nil, err
		}
		db, err := openDB(current, "rw")
		if err != nil {
			return nil, err
		}
		err = backup.Snapshot(ctx, db, j.SafetyBackup)
		if closeErr := db.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, fmt.Errorf("backup antes de importar: %w", err)
		}
		if err := syncDir(dir); err != nil {
			return nil, err
		}
	}
	if err := resetBackups(ctx, stagedDB, j.SafetyBackup, now, p.Manifest.IncludeTests); err != nil {
		return nil, fmt.Errorf("preparar banco importado: %w", err)
	}
	if err := syncTree(staging); err != nil {
		return nil, err
	}
	for _, part := range dirParts {
		if exists(filepath.Join(dataDir, part)) {
			j.Moves = append(j.Moves, move{part, filepath.Join("importacao", j.Previous, part)})
		}
		if exists(filepath.Join(staging, part)) {
			j.Moves = append(j.Moves, move{filepath.Join("importacao", p.Dir, part), part})
		}
	}
	for _, part := range []string{"lab.db", "lab.db-wal", "lab.db-shm"} {
		if exists(filepath.Join(dataDir, part)) {
			j.Moves = append(j.Moves, move{part, filepath.Join("importacao", j.Previous, part)})
		}
	}
	j.Moves = append(j.Moves, move{filepath.Join("importacao", p.Dir, "lab.db"), "lab.db"})
	if err := syncDir(importDir(root)); err != nil {
		return nil, err
	}
	if err := writeJSON(journalFile(root), j); err != nil {
		return nil, err
	}
	return j, nil
}

// A journal may predate cache exclusion and permission sanitation. Repair
// imported paths in place, whether each rename has happened or not. Keeping
// directory endpoints intact also keeps crash recovery and rollback valid.
func sanitizeResumedImport(ctx context.Context, root string, j *journal) error {
	data := filepath.Join(root, "dados")
	var dbFile, projects string
	var dirs []string
	for _, m := range j.Moves {
		if m.From != filepath.Join("importacao", j.Import.Dir, m.To) {
			continue
		}
		current := filepath.Join(data, m.From)
		if !exists(current) {
			current = filepath.Join(data, m.To)
		}
		switch m.To {
		case "lab.db":
			dbFile = current
		case partProjects:
			projects = current
			dirs = append(dirs, current)
		default:
			dirs = append(dirs, current)
		}
	}
	if dbFile == "" || projects == "" {
		return invalid("registro de recuperação sem banco ou diretório de projetos")
	}
	if err := inspectDB(ctx, dbFile, &j.Import); err != nil {
		return err
	}
	if err := rebuildProjectDirs(ctx, dbFile, projects); err != nil {
		return err
	}
	if j.Import.Manifest.Sizes != nil {
		j.Import.Manifest.Sizes[partProjects] = 0
	}
	for _, dir := range dirs {
		if err := syncTree(dir); err != nil {
			return err
		}
	}
	return nil
}

// Project records are authoritative; Git commands only see empty directories
// until prepareRepository clones from the stored remote.
func rebuildProjectDirs(ctx context.Context, dbFile, dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return invalid("%s não é um diretório de projetos", dir)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	db, err := openDB(dbFile, "ro")
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT id FROM projetos")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if !validRecordID(id) {
			return invalid("identificador incompatível em projetos/%s", id)
		}
		if err := os.Mkdir(filepath.Join(dir, id), 0o755); err != nil {
			return err
		}
	}
	return rows.Err()
}

func validateJournal(j *journal) error {
	if !validStagingDir(j.Import.Dir) || filepath.Base(j.Previous) != j.Previous || !strings.HasPrefix(j.Previous, "anterior-") || strings.ContainsAny(j.Previous, `/\`) || j.Completed < 0 || j.Completed > len(j.Moves) || len(j.Moves) == 0 {
		return invalid("registro de recuperação da importação inválido")
	}
	allowed := append(append([]string{}, dirParts...), "lab.db", "lab.db-wal", "lab.db-shm")
	seen := map[move]bool{}
	for _, m := range j.Moves {
		valid := false
		for _, part := range allowed {
			if m.From == part && m.To == filepath.Join("importacao", j.Previous, part) {
				valid = true
			}
			if part != "lab.db-wal" && part != "lab.db-shm" && m.From == filepath.Join("importacao", j.Import.Dir, part) && m.To == part {
				valid = true
			}
		}
		if !valid || seen[m] {
			return invalid("troca inválida no registro de recuperação")
		}
		seen[m] = true
	}
	return nil
}

func resetBackups(ctx context.Context, file, safety string, now time.Time, includeTests bool) error {
	db, err := openDB(file, "rw")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM backups; DELETE FROM sessoes"); err != nil {
		return err
	}
	if !includeTests {
		// Keep run/report history, but never reuse uploads whose code was omitted.
		if _, err := tx.ExecContext(ctx, "DELETE FROM envios; UPDATE projetos SET dados=json_remove(dados,'$.envio')"); err != nil {
			return err
		}
	}
	if safety != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO backups (arquivo, tamanho, motivo, ok, erro, feito_em) VALUES (?, ?, 'antes-de-importar', 1, '', ?)`, safety, fileSize(safety), now.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	// A test queued/running on the source must never start automatically on a
	// different machine. Keep its history, explicitly marked as interrupted.
	rows, err := tx.QueryContext(ctx, "SELECT id,status,dados FROM execucoes WHERE status IN (?,?)", lab.StatusQueued, lab.StatusRunning)
	if err != nil {
		return err
	}
	var interrupted []lab.Run
	for rows.Next() {
		var e lab.Run
		var data []byte
		var id, status string
		if err := rows.Scan(&id, &status, &data); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(data, &e); err != nil {
			rows.Close()
			return err
		}
		e.ID, e.Status = id, status
		if err := e.Finish(lab.StatusStopped, "teste não retomado após importar o estado de outra máquina", now); err != nil {
			rows.Close()
			return err
		}
		interrupted = append(interrupted, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, e := range interrupted {
		// Patch only lifecycle fields: preserve the rest of the imported JSON.
		patch, err := json.Marshal(struct {
			Status     string     `json:"status"`
			Error      string     `json:"erro"`
			FinishedAt *time.Time `json:"terminada_em"`
			Steps      []lab.Step `json:"etapas,omitempty"`
		}{e.Status, e.Error, e.FinishedAt, e.Steps})
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE execucoes SET status=?,terminada_em=?,dados=json_patch(dados,?) WHERE id=?", e.Status, now.Format(time.RFC3339), string(patch), e.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return checkpointDB(ctx, db)
}

func checkpointDB(ctx context.Context, db *sql.DB) error {
	var busy, total, checkpointed int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &total, &checkpointed); err != nil {
		return err
	}
	if busy != 0 {
		return errors.New("checkpoint do banco importado ocupado")
	}
	return nil
}

func syncTree(root string) error {
	var dirs []string
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		const permissionBits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
		if mode := importedMode(info.Mode(), d.IsDir()); info.Mode()&permissionBits != mode {
			if err := os.Chmod(path, mode); err != nil {
				return err
			}
		}
		if d.IsDir() {
			dirs = append(dirs, path)
		} else if d.Type().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			err = f.Sync()
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := syncDir(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}

func swap(root string, j *journal) error {
	for j.Completed < len(j.Moves) {
		m := j.Moves[j.Completed]
		if err := performMove(root, m); err != nil {
			return err
		}
		j.Completed++
		if err := writeJSON(journalFile(root), j); err != nil {
			return err
		}
	}
	return nil
}

func performMove(root string, m move) error {
	from, to := filepath.Join(root, "dados", m.From), filepath.Join(root, "dados", m.To)
	_, srcErr := os.Lstat(from)
	_, dstErr := os.Lstat(to)
	if srcErr != nil && !errors.Is(srcErr, os.ErrNotExist) {
		return srcErr
	}
	if dstErr != nil && !errors.Is(dstErr, os.ErrNotExist) {
		return dstErr
	}
	if errors.Is(srcErr, os.ErrNotExist) && dstErr == nil {
		// The preceding process renamed this entry but did not persist progress.
		if err := syncDir(filepath.Dir(from)); err != nil {
			return err
		}
		return syncDir(filepath.Dir(to))
	}
	if srcErr != nil || dstErr == nil {
		return fmt.Errorf("troca de %s para %s ambígua; dados preservados", m.From, m.To)
	}
	return durableRename(from, to)
}

func journalOutcome(root string, j *journal, ok bool) *Outcome {
	return &Outcome{OK: ok, Error: j.Error, AppliedAt: time.Now().UTC().Format(time.RFC3339), Import: &j.Import, SafetyBackup: j.SafetyBackup, PreviousDir: filepath.Join(importDir(root), j.Previous)}
}

// CompletePending removes recovery metadata only after the caller successfully
// initialized the imported lab. painel.lock must remain held throughout.
func CompletePending(root string) error {
	stageMu.Lock()
	defer stageMu.Unlock()
	var j journal
	ok, err := readJSON(journalFile(root), &j)
	if err != nil || !ok {
		return err
	}
	if err := validateJournal(&j); err != nil {
		return err
	}
	if j.Rollback || j.Completed != len(j.Moves) {
		return errors.New("importação ainda não terminou a troca de dados")
	}
	if err := writeJSON(outcomeFile(root), journalOutcome(root, &j, true)); err != nil {
		return err
	}
	if err := os.Remove(pendingFile(root)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncDir(importDir(root)); err != nil {
		return err
	}
	if err := os.Remove(journalFile(root)); err != nil {
		return err
	}
	if err := syncDir(importDir(root)); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(importDir(root), j.Import.Dir)); err != nil {
		return err
	}
	return syncDir(importDir(root))
}

// RollbackPending restores all original paths if initialization of the imported
// lab failed. The caller must first close every handle to the imported database.
func RollbackPending(root string, cause error) (*Outcome, error) {
	stageMu.Lock()
	defer stageMu.Unlock()
	var j journal
	ok, err := readJSON(journalFile(root), &j)
	if err != nil || !ok {
		return nil, err
	}
	if err := validateJournal(&j); err != nil {
		return nil, err
	}
	unlock, err := database.LockState(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	j.Rollback, j.Error = true, cause.Error()
	if err := writeJSON(journalFile(root), &j); err != nil {
		return nil, err
	}
	return rollback(root, &j)
}

func rollback(root string, j *journal) (*Outcome, error) {
	if j.Completed == len(j.Moves) {
		// These sidecars belong to the imported DB, never to the original DB,
		// whose sidecars were moved out before the imported DB was installed.
		for _, suffix := range []string{"-wal", "-shm"} {
			if err := os.Remove(filepath.Join(root, "dados", "lab.db"+suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		if err := syncDir(filepath.Join(root, "dados")); err != nil {
			return nil, err
		}
	}
	// Reconcile a rename that completed before its progress record was written.
	if j.Completed < len(j.Moves) {
		m := j.Moves[j.Completed]
		if !exists(filepath.Join(root, "dados", m.From)) && exists(filepath.Join(root, "dados", m.To)) {
			j.Completed++
		}
	}
	for j.Completed > 0 {
		m := j.Moves[j.Completed-1]
		if err := performMove(root, move{m.To, m.From}); err != nil {
			return nil, fmt.Errorf("recuperação interrompida; inicie o painel novamente para retomá-la: %w", err)
		}
		j.Completed--
		if err := writeJSON(journalFile(root), j); err != nil {
			return nil, err
		}
	}
	j.Import.Confirmed = false
	if err := writeJSON(pendingFile(root), &j.Import); err != nil {
		return nil, err
	}
	o := journalOutcome(root, j, false)
	if err := writeJSON(outcomeFile(root), o); err != nil {
		return nil, err
	}
	if err := os.Remove(journalFile(root)); err != nil {
		return nil, err
	}
	if err := syncDir(importDir(root)); err != nil {
		return nil, err
	}
	log.Printf("importação revertida; dados anteriores restaurados: %s", j.Error)
	return o, nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// Import refuses while the panel runs and initializes the new lab before
// committing, just like startup after an import confirmed through the panel.
func Import(ctx context.Context, root, file string) (*Outcome, error) {
	unlock, err := lockPanel(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if exists(journalFile(root)) {
		return nil, errors.New("uma importação anterior foi interrompida: inicie o painel para concluí-la antes de importar outra")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := Stage(ctx, root, f); err != nil {
		return nil, err
	}
	if err := Confirm(root); err != nil {
		return nil, err
	}
	o, err := ApplyPending(ctx, root)
	if err != nil {
		return nil, err
	}
	if o == nil || !o.OK {
		if o == nil {
			return nil, ErrNoPending
		}
		return o, errors.New(o.Error)
	}
	l, err := lab.LoadLab(root)
	if err != nil {
		reverted, rollbackErr := RollbackPending(root, err)
		return reverted, errors.Join(err, rollbackErr)
	}
	if err := l.Close(); err != nil {
		return nil, err
	}
	if err := CompletePending(root); err != nil {
		return nil, err
	}
	return o, nil
}
