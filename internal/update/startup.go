package update

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/notify"

	_ "modernc.org/sqlite"
)

// Marker is dados/atualizacao/pendente.json: written before the binary is replaced and
// removed once the new version proved it can serve. While it exists, a start of the
// target version that does not confirm is undone at the next start.
//
// On-disk startup protocol (all arrows describe completed disk operations):
//
//	absent marker ----------------------> Begin: no guard, no rollback
//	marker, Target != running version --> remove stale marker -> no guard
//	marker, Attempts = 0 ---------------> Begin: write Attempts = 1 -> guard
//	marker, Attempts >= 1 --------------> Begin: doomed guard -> Rollback
//	guard -- Confirm -------------------> remove marker -> write OK outcome
//	guard -- Interrupted ---------------> write Attempts = 0, only if disk
//	                                      Target AND CreatedAt still match
//	guard -- Rollback ------------------> restore DB iff schema changed
//	                                      -> replace executable with previous binary
//	                                      -> remove marker -> write failed outcome
//	rollback failure -------------------> preserve marker, write failed outcome
//
// Marker absence is authoritative even without an outcome: a crash between
// Confirm's marker removal and outcome write must never trigger rollback.
type Marker struct {
	Target         string `json:"versao_alvo"`
	Previous       string `json:"versao_anterior"`
	Executable     string `json:"executavel"`
	PreviousBinary string `json:"binario_anterior"`
	Backup         string `json:"backup"`
	PreviousSchema int    `json:"esquema_anterior"`
	CreatedAt      string `json:"criado_em"`
	By             string `json:"por,omitempty"`
	// Attempts counts the starts of the target version that began without confirming.
	Attempts int `json:"tentativas"`
}

// Outcome is dados/atualizacao/ultima.json.
type Outcome struct {
	OK       bool   `json:"ok"`
	Version  string `json:"versao"`
	Previous string `json:"versao_anterior"`
	Error    string `json:"erro,omitempty"`
	At       string `json:"em"`
	// Notified is set once the maintainers were told.
	Notified bool `json:"notificado"`
}

func markerFile(root string) string {
	return filepath.Join(root, "dados", "atualizacao", "pendente.json")
}

func outcomeFile(dir string) string { return filepath.Join(dir, "ultima.json") }

func readOutcome(dir string) (*Outcome, error) {
	var o Outcome
	if ok, err := readJSON(outcomeFile(dir), &o); !ok || err != nil {
		return nil, err
	}
	return &o, nil
}

// Replaceable in tests.
var (
	restoreBackup = backup.Restore
	readSchema    = schemaOfFile
)

// Guard supervises the first start after an update. A nil Guard (no update pending) is
// safe to use.
type Guard struct {
	root   string
	marker Marker
	doomed error

	mu        sync.Mutex
	confirmed bool
}

// Begin inspects the update marker at panel startup, with dados/painel.lock held and
// before the database opens. It returns nil when no update is pending for this version.
func Begin(root, current string) (*Guard, error) {
	var m Marker
	ok, err := readJSON(markerFile(root), &m)
	if err != nil {
		return nil, fmt.Errorf("ler o marcador da atualização: %w", err)
	}
	if !ok {
		return nil, nil
	}
	if m.Target != current {
		// The swap never happened (crash before it) or the previous binary is back: stale.
		os.Remove(markerFile(root))
		return nil, nil
	}
	g := &Guard{root: root, marker: m}
	if m.Attempts >= 1 {
		g.doomed = errors.New("a versão nova iniciou antes e não chegou a confirmar o funcionamento (falhou ou foi interrompida)")
		return g, nil
	}
	g.marker.Attempts = 1
	if err := writeJSON(markerFile(root), g.marker); err != nil {
		return nil, err
	}
	return g, nil
}

// Doomed is non-nil when the new version already failed to start once: roll back
// without trying again.
func (g *Guard) Doomed() error {
	if g == nil {
		return nil
	}
	return g.doomed
}

// Confirmed reports whether the new version was confirmed (or there is nothing to confirm).
func (g *Guard) Confirmed() bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.confirmed
}

// Confirm records success: the marker goes away first (a crash in between must not
// look like a failed start), then the outcome is written.
func (g *Guard) Confirm() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.confirmed {
		return nil
	}
	if err := os.Remove(markerFile(g.root)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	g.confirmed = true
	log.Printf("atualização para %s confirmada", g.marker.Target)
	return writeOutcome(g.root, Outcome{OK: true, Version: g.marker.Target, Previous: g.marker.Previous, At: now()})
}

// Interrupted gives the attempt back: the panel was stopped on purpose before it could
// confirm, which says nothing about the new version.
func (g *Guard) Interrupted() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.confirmed {
		return
	}
	// A newer update installed in the meantime owns the marker now; keep its protection.
	var onDisk Marker
	if ok, err := readJSON(markerFile(g.root), &onDisk); err != nil || !ok || onDisk.Target != g.marker.Target || onDisk.CreatedAt != g.marker.CreatedAt {
		return
	}
	g.marker.Attempts = 0
	if err := writeJSON(markerFile(g.root), g.marker); err != nil {
		log.Printf("atualização: devolver a tentativa: %v", err)
	}
}

// Rollback undoes the update after a failed start. The caller must have released
// dados/painel.lock and closed the database (backup.Restore takes the lock) and
// re-executes the process afterwards. The database is restored from the pre-update
// backup only when its schema version changed; the previous binary goes back in place.
func (g *Guard) Rollback(ctx context.Context, cause error) error {
	if g == nil {
		return nil
	}
	m := g.marker
	log.Printf("atualização para %s falhou (%v): voltando para %s", m.Target, cause, m.Previous)
	fail := func(err error) error {
		writeOutcome(g.root, Outcome{Version: m.Target, Previous: m.Previous, Error: fmt.Sprintf("%v; a volta para a versão anterior falhou: %v", cause, err), At: now()})
		return err
	}
	if changed, err := schemaChanged(ctx, g.root, m.PreviousSchema); err != nil {
		return fail(err)
	} else if changed {
		if m.Backup == "" {
			return fail(errors.New("o esquema do banco mudou e não há backup da atualização"))
		}
		if err := restoreBackup(ctx, g.root, m.Backup); err != nil {
			return fail(fmt.Errorf("restaurar o backup %s: %w", m.Backup, err))
		}
		log.Printf("atualização: banco restaurado de %s", m.Backup)
	}
	if info, err := os.Stat(m.PreviousBinary); err != nil || !info.Mode().IsRegular() {
		return fail(fmt.Errorf("o binário anterior %s não está disponível", m.PreviousBinary))
	}
	if err := os.Rename(m.PreviousBinary, m.Executable); err != nil {
		return fail(fmt.Errorf("devolver o binário anterior: %w", err))
	}
	if err := syncDir(filepath.Dir(m.Executable)); err != nil {
		log.Printf("atualização: sincronizar o diretório: %v", err)
	}
	// One rollback at most: without the marker the previous version starts normally.
	if err := os.Remove(markerFile(g.root)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	return writeOutcome(g.root, Outcome{Version: m.Target, Previous: m.Previous, Error: cause.Error(), At: now()})
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func writeOutcome(root string, o Outcome) error {
	dir := filepath.Join(root, "dados", "atualizacao")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return writeJSON(outcomeFile(dir), o)
}

// AnnounceOutcome tells the maintainers, once, how the last update ended.
func (s *Service) AnnounceOutcome() {
	s.announce.Lock()
	defer s.announce.Unlock()
	o, err := readOutcome(s.dir())
	if err != nil || o == nil || o.Notified || s.Notify == nil {
		return
	}
	if o.OK {
		s.Notify.SendToRole("mantenedor", notify.KindUpdate, "Atualizado para v"+o.Version, "/servidor")
	} else {
		s.Notify.SendToRole("mantenedor", notify.KindUpdateFailed, fmt.Sprintf("A atualização para v%s falhou e o laboratório voltou para %s: %s", o.Version, versionLabel(o.Previous), o.Error), "/servidor")
	}
	o.Notified = true
	if err := writeJSON(outcomeFile(s.dir()), o); err != nil {
		log.Printf("atualização: registrar o aviso: %v", err)
	}
}

func versionLabel(v string) string {
	if _, ok := parseVersion(v); ok {
		return "v" + v
	}
	return v
}

// schemaChanged compares the database on disk with the schema recorded before the
// update. A database that cannot be read counts as changed.
func schemaChanged(ctx context.Context, root string, previous int) (bool, error) {
	file := filepath.Join(root, "dados", "lab.db")
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	current, err := readSchema(ctx, file)
	if err != nil {
		log.Printf("atualização: esquema do banco ilegível (%v): tratando como alterado", err)
		return true, nil
	}
	return current != previous, nil
}

func schemaOfFile(ctx context.Context, file string) (int, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return 0, err
	}
	u := url.URL{Scheme: "file", Path: abs}
	q := u.Query()
	q.Set("mode", "rw")
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return SchemaVersion(ctx, db)
}

// SchemaVersion reads the golang-migrate version, falling back to PRAGMA user_version
// for databases from before golang-migrate. A dirty or unrecorded version is an error.
func SchemaVersion(ctx context.Context, db *sql.DB) (int, error) {
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name='schema_migrations' AND type='table'").Scan(&tables); err != nil {
		return 0, err
	}
	var v int
	if tables == 0 {
		if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
			return 0, err
		}
		return v, nil
	}
	var dirty bool
	if err := db.QueryRowContext(ctx, "SELECT version, dirty FROM schema_migrations").Scan(&v, &dirty); err != nil {
		return 0, err
	}
	if dirty {
		return 0, fmt.Errorf("o banco ficou no meio de uma migração (versão %d)", v)
	}
	return v, nil
}
