// Package database manages the SQLite persistence layer for the lab.
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

type DB struct {
	DB     *sql.DB
	unlock func()
}

// Open opens the database under root, applies migrations, and imports legacy file data once.
func Open(root string) (*DB, error) {
	unlock, err := lockState(root, syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	opened := false
	defer func() {
		if !opened {
			unlock()
		}
	}()
	dir := filepath.Join(root, "dados")
	path, err := filepath.Abs(filepath.Join(dir, "lab.db"))
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = file.Chmod(0o600)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path}
	sqlDB, err := sql.Open("sqlite", u.String()+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(1)
	b := &DB{DB: sqlDB, unlock: unlock}
	if err = b.Migrate(); err == nil {
		err = b.importLegacy(dir)
	}
	if err != nil {
		sqlDB.Close()
		return nil, err
	}
	opened = true
	return b, nil
}

func (b *DB) Close() error {
	err := b.DB.Close()
	if b.unlock != nil {
		b.unlock()
	}
	return err
}

// LockState excludes all database users while paths are replaced during an
// import or restore. Normal database opens share this lock, including CLI users.
func LockState(root string) (func(), error) {
	return lockState(root, syscall.LOCK_EX)
}

func lockState(root string, mode int) (func(), error) {
	dir := filepath.Join(root, "dados")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(dir, "estado.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), mode|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("banco em uso ou substituição de estado em andamento: %w", err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
			file.Close()
		})
	}, nil
}

// Migrate applies pending migrations with golang-migrate; each one runs in its own transaction.
func (b *DB) Migrate() error {
	src, err := iofs.New(migrations, "migrations")
	if err != nil {
		return err
	}
	// The driver is never closed: its Close would close b.DB, which the lab keeps using.
	driver, err := sqlite.WithInstance(b.DB, &sqlite.Config{})
	if err != nil {
		return err
	}
	m, err := migrate.NewWithInstance("iofs", src, "sqlite", driver)
	if err != nil {
		return err
	}
	latest, err := LatestVersion()
	if err != nil {
		return err
	}
	version, dirty, err := m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		// Databases from before golang-migrate kept the version in PRAGMA user_version.
		var legacy int
		if err = b.DB.QueryRow("PRAGMA user_version").Scan(&legacy); err != nil {
			return err
		}
		if legacy > 0 {
			if legacy > latest {
				return ErrNewerDatabase
			}
			if err = m.Force(legacy); err != nil {
				return err
			}
		}
	} else if err != nil {
		return err
	} else if int(version) > latest {
		return ErrNewerDatabase
	} else if dirty {
		// Each migration runs in a transaction, so a failed one was rolled back: retry from the previous version.
		previous := int(version) - 1
		if previous < 1 {
			previous = database.NilVersion
		}
		if err = m.Force(previous); err != nil {
			return err
		}
	}
	if err = m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migração: %w", err)
	}
	return nil
}

// ErrNewerDatabase means the database was migrated by a newer lab-carga than this binary.
var ErrNewerDatabase = errors.New("banco criado por uma versão mais nova do lab-carga")

// LatestVersion is the highest embedded migration number.
func LatestVersion() (int, error) {
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return 0, err
	}
	latest := 0
	for _, entry := range entries {
		number, _, _ := strings.Cut(entry.Name(), "_")
		version, err := strconv.Atoi(number)
		if err != nil {
			return 0, fmt.Errorf("migração inválida: %s", entry.Name())
		}
		latest = max(latest, version)
	}
	return latest, nil
}

// ValidateSchema compares an imported database with the embedded schema at its
// declared version, including columns, foreign keys, and indexes. Integrity alone
// does not detect a missing application table or a falsified migration version.
func ValidateSchema(ctx context.Context, db *sql.DB, version int) error {
	reference, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return err
	}
	defer reference.Close()
	reference.SetMaxOpenConns(1)
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		number, _, _ := strings.Cut(entry.Name(), "_")
		n, err := strconv.Atoi(number)
		if err != nil {
			return err
		}
		if n > version {
			continue
		}
		script, err := migrations.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return err
		}
		if _, err := reference.ExecContext(ctx, string(script)); err != nil {
			return err
		}
	}
	const objects = `SELECT type,name FROM sqlite_schema
		WHERE NOT (type IN ('table','index') AND name LIKE 'sqlite\_%' ESCAPE '\')
		AND NOT (type='table' AND name IN ('schema_migrations','importacao_legada'))
		AND NOT (type='index' AND name='version_unique' AND tbl_name='schema_migrations')
		ORDER BY type,name`
	expected, err := schemaRows(ctx, reference, objects)
	if err != nil {
		return err
	}
	actual, err := schemaRows(ctx, db, objects)
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("tabelas ou índices não correspondem à versão do esquema")
	}
	rows, err := reference.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type='table' ORDER BY name")
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, table)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, table := range tables {
		var expectedSQL, actualSQL string
		if err := reference.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='table' AND name=?", table).Scan(&expectedSQL); err != nil {
			return err
		}
		if err := db.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='table' AND name=?", table).Scan(&actualSQL); err != nil {
			return err
		}
		if schemaChecks(expectedSQL) != schemaChecks(actualSQL) {
			return fmt.Errorf("restrições CHECK da tabela %s incompatíveis", table)
		}
		for _, query := range []string{
			`SELECT name,type,"notnull",dflt_value,pk,hidden FROM pragma_table_xinfo(?) ORDER BY cid`,
			`SELECT id,seq,"table","from","to",on_update,on_delete,"match" FROM pragma_foreign_key_list(?) ORDER BY id,seq`,
			`SELECT name,"unique",origin,partial FROM pragma_index_list(?) ORDER BY name`,
		} {
			expected, err := schemaRows(ctx, reference, query, table)
			if err != nil {
				return err
			}
			actual, err := schemaRows(ctx, db, query, table)
			if err != nil {
				return err
			}
			if actual != expected {
				return fmt.Errorf("estrutura da tabela %s não corresponde à versão do esquema", table)
			}
		}
	}
	// Index names alone are insufficient: their columns and collations matter.
	indexes, err := reference.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type='index' ORDER BY name")
	if err != nil {
		return err
	}
	var names []string
	for indexes.Next() {
		var name string
		if err := indexes.Scan(&name); err != nil {
			indexes.Close()
			return err
		}
		names = append(names, name)
	}
	err = indexes.Err()
	indexes.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		const query = `SELECT seqno,cid,name,"desc",coll,"key" FROM pragma_index_xinfo(?) ORDER BY seqno`
		expected, err := schemaRows(ctx, reference, query, name)
		if err != nil {
			return err
		}
		actual, err := schemaRows(ctx, db, query, name)
		if err != nil {
			return err
		}
		if actual != expected {
			return fmt.Errorf("estrutura do índice %s inválida", name)
		}
	}
	return nil
}

// SQLite's table/index pragmas do not expose CHECK expressions. Compare their
// token streams separately, ignoring formatting but preserving quoted values.
func schemaChecks(statement string) string {
	var checks strings.Builder
	for i := 0; i < len(statement); {
		if next := skipSQLLiteral(statement, i); next != i {
			i = next
			continue
		}
		start := i
		for i < len(statement) && (statement[i] == '_' || statement[i] >= 'a' && statement[i] <= 'z' || statement[i] >= 'A' && statement[i] <= 'Z' || statement[i] >= '0' && statement[i] <= '9') {
			i++
		}
		if start == i {
			i++
			continue
		}
		if !strings.EqualFold(statement[start:i], "check") {
			continue
		}
		for i < len(statement) {
			if strings.ContainsRune(" \t\r\n\f", rune(statement[i])) {
				i++
			} else if strings.HasPrefix(statement[i:], "--") || strings.HasPrefix(statement[i:], "/*") {
				i = skipSQLLiteral(statement, i)
			} else {
				break
			}
		}
		if i == len(statement) || statement[i] != '(' {
			return "CHECK inválido"
		}
		depth := 0
		for i < len(statement) {
			if next := skipSQLLiteral(statement, i); next != i {
				// Quoted values/identifiers remain byte-for-byte significant;
				// comments are not part of the expression's semantics.
				if statement[i] != '-' && statement[i] != '/' {
					checks.WriteString(statement[i:next])
				}
				i = next
				continue
			}
			c := statement[i]
			i++
			switch c {
			case '(':
				depth++
			case ')':
				depth--
			}
			if !strings.ContainsRune(" \t\r\n\f", rune(c)) {
				if c >= 'A' && c <= 'Z' {
					c += 'a' - 'A'
				}
				checks.WriteByte(c)
			}
			if depth == 0 {
				checks.WriteByte(0)
				break
			}
		}
	}
	return checks.String()
}

func skipSQLLiteral(sql string, start int) int {
	if strings.HasPrefix(sql[start:], "--") {
		if end := strings.IndexByte(sql[start:], '\n'); end >= 0 {
			return start + end + 1
		}
		return len(sql)
	}
	if strings.HasPrefix(sql[start:], "/*") {
		if end := strings.Index(sql[start+2:], "*/"); end >= 0 {
			return start + end + 4
		}
		return len(sql)
	}
	quote := sql[start]
	if quote != '\'' && quote != '"' && quote != '`' && quote != '[' {
		return start
	}
	if quote == '[' {
		quote = ']'
	}
	for i := start + 1; i < len(sql); i++ {
		if sql[i] == quote {
			if quote != ']' && i+1 < len(sql) && sql[i+1] == quote {
				i++
				continue
			}
			return i + 1
		}
	}
	return len(sql)
}

func schemaRows(ctx context.Context, db *sql.DB, query string, args ...any) (string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return "", err
	}
	var result [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return "", err
		}
		result = append(result, values)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	b, err := json.Marshal(result)
	return string(b), err
}

type executor interface {
	Exec(string, ...any) (sql.Result, error)
}

type metadata struct {
	ID         string     `json:"id"`
	Upload     string     `json:"envio"`
	Project    string     `json:"projeto"`
	Branch     string     `json:"branch"`
	Commit     string     `json:"commit"`
	Condition  string     `json:"condicao"`
	UserID     int64      `json:"usuario_id"`
	Status     string     `json:"status"`
	CreatedAtM time.Time  `json:"criado_em"`
	CreatedAtF time.Time  `json:"criada_em"`
	UpdatedAt  *time.Time `json:"atualizado_em"`
	FinishedAt *time.Time `json:"terminada_em"`
}

func formatTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

func saveRecord(ex executor, table string, data []byte) error {
	var m metadata
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if m.ID == "" {
		return errors.New("registro sem id")
	}
	var err error
	switch table {
	case "projetos":
		updated := m.CreatedAtM
		if m.UpdatedAt != nil {
			updated = *m.UpdatedAt
		}
		_, err = ex.Exec(`INSERT INTO projetos(id,dados,criado_em,atualizado_em) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET dados=excluded.dados, atualizado_em=excluded.atualizado_em`, m.ID, string(data), formatTime(m.CreatedAtM), formatTime(updated))
	case "envios":
		_, err = ex.Exec(`INSERT INTO envios(id,projeto,commit_sha,dados,criado_em) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET projeto=excluded.projeto,commit_sha=excluded.commit_sha,dados=excluded.dados`, m.ID, m.Project, m.Commit, string(data), formatTime(m.CreatedAtM))
	case "execucoes":
		var finished, userID any
		if m.UserID != 0 {
			userID = m.UserID
		}
		if m.FinishedAt != nil {
			finished = formatTime(*m.FinishedAt)
		}
		_, err = ex.Exec(`INSERT INTO execucoes(id,envio,projeto,branch,commit_sha,usuario_id,status,condicao,dados,criada_em,terminada_em) VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET envio=excluded.envio,projeto=excluded.projeto,branch=excluded.branch,commit_sha=excluded.commit_sha,status=excluded.status,condicao=excluded.condicao,dados=excluded.dados,terminada_em=excluded.terminada_em`, m.ID, m.Upload, m.Project, m.Branch, m.Commit, userID, m.Status, m.Condition, string(data), formatTime(m.CreatedAtF), finished)
	default:
		return errors.New("tipo de registro inválido")
	}
	return err
}

func (b *DB) SaveProject(d []byte) error { return saveRecord(b.DB, "projetos", d) }
func (b *DB) SaveUpload(d []byte) error  { return saveRecord(b.DB, "envios", d) }
func (b *DB) SaveRun(d []byte) error     { return saveRecord(b.DB, "execucoes", d) }

func (b *DB) loadRecord(table, key, id string) ([]byte, error) {
	var d []byte
	err := b.DB.QueryRow("SELECT dados FROM "+table+" WHERE "+key+" = ?", id).Scan(&d)
	if errors.Is(err, sql.ErrNoRows) {
		err = os.ErrNotExist
	}
	return d, err
}

func (b *DB) LoadProject(id string) ([]byte, error) { return b.loadRecord("projetos", "id", id) }
func (b *DB) LoadUpload(id string) ([]byte, error)  { return b.loadRecord("envios", "id", id) }
func (b *DB) LoadRun(id string) ([]byte, error) {
	var d []byte
	err := b.DB.QueryRow("SELECT json_set(dados, '$.usuario_id', coalesce(usuario_id, 0)) FROM execucoes WHERE id = ?", id).Scan(&d)
	if errors.Is(err, sql.ErrNoRows) {
		err = os.ErrNotExist
	}
	return d, err
}

func (b *DB) LoadReport(id string) ([]byte, error) {
	return b.loadRecord("relatorios", "execucao", id)
}

func (b *DB) SaveReport(id string, d []byte) error {
	if !json.Valid(d) {
		return errors.New("relatório JSON inválido")
	}
	_, err := b.DB.Exec(`INSERT INTO relatorios(execucao,dados) VALUES(?,?) ON CONFLICT(execucao) DO UPDATE SET dados=excluded.dados`, id, string(d))
	return err
}

func (b *DB) DeleteProject(id string) error {
	r, err := b.DB.Exec("DELETE FROM projetos WHERE id=?", id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return os.ErrNotExist
	}
	return err
}

func (b *DB) queryRows(query string, args ...any) ([][]byte, error) {
	rows, err := b.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list [][]byte
	for rows.Next() {
		var d []byte
		if err = rows.Scan(&d); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

func (b *DB) ListProjects() ([][]byte, error) {
	return b.queryRows("SELECT dados FROM projetos ORDER BY id")
}

func (b *DB) ListUploads() ([][]byte, error) {
	return b.queryRows("SELECT dados FROM envios ORDER BY criado_em DESC, id DESC")
}

func (b *DB) ListRuns(status string) ([][]byte, error) {
	if status != "" {
		return b.queryRows("SELECT json_set(dados, '$.usuario_id', coalesce(usuario_id, 0)) FROM execucoes WHERE status=? ORDER BY criada_em DESC,id DESC", status)
	}
	return b.queryRows("SELECT json_set(dados, '$.usuario_id', coalesce(usuario_id, 0)) FROM execucoes ORDER BY criada_em DESC,id DESC")
}

func (b *DB) importLegacy(dir string) error {
	tx, err := b.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS importacao_legada (concluida INTEGER NOT NULL)`); err != nil {
		return err
	}
	var n int
	if err = tx.QueryRow("SELECT count(*) FROM importacao_legada").Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return tx.Commit()
	}
	if err = tx.QueryRow("SELECT (SELECT count(*) FROM projetos)+(SELECT count(*) FROM envios)+(SELECT count(*) FROM execucoes)").Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		for _, pair := range [][2]string{{"projetos", "projeto.json"}, {"envios", "envio.json"}, {"execucoes", "execucao.json"}} {
			folder := filepath.Join(dir, pair[0])
			entries, e := os.ReadDir(folder)
			if errors.Is(e, os.ErrNotExist) {
				continue
			}
			if e != nil {
				return e
			}
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				file := filepath.Join(folder, entry.Name(), pair[1])
				d, e := os.ReadFile(file)
				if errors.Is(e, os.ErrNotExist) {
					continue
				}
				if e != nil {
					return e
				}
				if e = saveRecord(tx, pair[0], d); e != nil {
					return fmt.Errorf("importar %s: %w", file, e)
				}
				if pair[0] == "execucoes" {
					var m metadata
					json.Unmarshal(d, &m)
					repFile := filepath.Join(folder, entry.Name(), "relatorio.json")
					rel, e := os.ReadFile(repFile)
					if e == nil {
						if !json.Valid(rel) {
							return fmt.Errorf("importar %s: JSON inválido", repFile)
						}
						if _, e = tx.Exec("INSERT INTO relatorios(execucao,dados) VALUES(?,?)", m.ID, string(rel)); e != nil {
							return e
						}
					} else if !errors.Is(e, os.ErrNotExist) {
						return e
					}
				}
			}
		}
	}
	if _, err = tx.Exec("INSERT INTO importacao_legada(concluida) VALUES(1)"); err != nil {
		return err
	}
	return tx.Commit()
}
