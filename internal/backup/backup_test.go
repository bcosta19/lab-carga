package backup

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/database"
	migratesqlite "github.com/golang-migrate/migrate/v4/database/sqlite"
)

func testDatabase(t *testing.T, root string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "dados"), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "dados", "lab.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE backups (id INTEGER PRIMARY KEY, arquivo TEXT NOT NULL, tamanho INTEGER NOT NULL DEFAULT 0, motivo TEXT NOT NULL, ok INTEGER NOT NULL, erro TEXT NOT NULL DEFAULT '', feito_em TEXT NOT NULL); CREATE TABLE dados (valor TEXT); INSERT INTO dados VALUES ('original')`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestCreateAndIntegrity(t *testing.T) {
	root := t.TempDir()
	db := testDatabase(t, root)
	ctx := context.Background()
	file, err := Create(ctx, db, root, Default(), "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckIntegrity(ctx, file); err != nil {
		t.Fatal(err)
	}
	var reason string
	var ok int
	var size int64
	if err := db.QueryRow(`SELECT motivo, ok, tamanho FROM backups`).Scan(&reason, &ok, &size); err != nil {
		t.Fatal(err)
	}
	if reason != "manual" || ok != 1 || size <= 0 {
		t.Fatalf("unexpected record: %s %d %d", reason, ok, size)
	}
	invalid := filepath.Join(root, "invalido.db")
	if err := os.WriteFile(invalid, []byte("não é sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if CheckIntegrity(ctx, invalid) == nil {
		t.Fatal("invalid file accepted")
	}
	if _, err := Create(ctx, db, root, Default(), "../fora"); err == nil {
		t.Fatal("unsafe name accepted")
	}
}

func TestRetention(t *testing.T) {
	now := time.Date(2026, 11, 12, 12, 30, 0, 0, time.UTC)
	copies := []existingCopy{
		{"atual", now, false},
		{"mesma-hora", now.Add(-time.Minute), false},
		{"hora-anterior", now.Add(-time.Hour), false},
		{"ontem", now.AddDate(0, 0, -1), false},
		{"semana-passada", now.AddDate(0, 0, -7), false},
		{"antiga", now.AddDate(0, 0, -30), false},
	}
	for i := range 11 {
		copies = append(copies, existingCopy{time.Duration(i).String(), now.Add(-time.Duration(i) * time.Hour), true})
	}
	remove := selectRetention(copies, Config{Hourly: 2, Daily: 2, Weekly: 2}, now)
	got := map[string]bool{}
	for _, item := range remove {
		got[item] = true
	}
	for _, name := range []string{"mesma-hora", "antiga", "10ns"} {
		if !got[name] {
			t.Errorf("should remove %s: %v", name, remove)
		}
	}
	for _, name := range []string{"atual", "hora-anterior", "ontem", "semana-passada", "9ns"} {
		if got[name] {
			t.Errorf("should not remove %s", name)
		}
	}
}

func seedRestore(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`
		INSERT INTO projetos (id, dados, criado_em, atualizado_em) VALUES ('p', '{"id":"p","nome":"original"}', 'now', 'now');
		INSERT INTO usuarios (id, login, nome, senha_hash, papel, criado_em, atualizado_em) VALUES (1, 'dev', 'Dev', 'fixture', 'dev', 'now', 'now');
		INSERT INTO sessoes (token_hash, usuario_id, criada_em, expira_em, ultimo_uso) VALUES ('fixture', 1, 'now', 'later', 'now');
	`); err != nil {
		t.Fatal(err)
	}
}

func openRestoreTestDB(t *testing.T, file string) *sql.DB {
	t.Helper()
	addr, err := dsn(file, "ro")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func requireRestoreCount(t *testing.T, db *sql.DB, query string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d, want %d (%v)", query, got, want, err)
	}
}

func TestRestore(t *testing.T) {
	root := t.TempDir()
	live, err := database.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { live.Close() })
	seedRestore(t, live.DB)
	ctx := context.Background()
	file, err := Create(ctx, live.DB, root, Default(), "salvo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.DB.Exec(`UPDATE projetos SET dados = '{"id":"p","nome":"alterado"}'`); err != nil {
		t.Fatal(err)
	}
	if err := live.Close(); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(root, "dados", "painel.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, root, file); err == nil {
		t.Fatal("restore accepted active panel")
	}
	syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	lock.Close()
	if err := Restore(ctx, root, file); err != nil {
		t.Fatal(err)
	}
	restored := openRestoreTestDB(t, filepath.Join(root, "dados", "lab.db"))
	requireRestoreCount(t, restored, `SELECT count(*) FROM projetos WHERE id='p' AND json_extract(dados, '$.nome')='original'`, 1)
	requireRestoreCount(t, restored, `SELECT count(*) FROM usuarios WHERE id=1`, 1)
	requireRestoreCount(t, restored, `SELECT count(*) FROM sessoes`, 0)
	requireRestoreCount(t, restored, `SELECT count(*) FROM backups WHERE motivo='antes-de-restaurar'`, 1)
	source := openRestoreTestDB(t, file)
	requireRestoreCount(t, source, `SELECT count(*) FROM sessoes WHERE token_hash='fixture'`, 1)
	copies, err := filepath.Glob(filepath.Join(root, "dados", "backups", "antes-de-restaurar-*.db"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("safety copies: %v, %v", copies, err)
	}
	previous := openRestoreTestDB(t, copies[0])
	requireRestoreCount(t, previous, `SELECT count(*) FROM projetos WHERE id='p' AND json_extract(dados, '$.nome')='alterado'`, 1)
}

func TestRestorePastSchema(t *testing.T) {
	initial, err := os.ReadFile("../database/migrations/0001_initial.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []bool{false, true} {
		name := "schema_migrations"
		if legacy {
			name = "user_version"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			live, err := database.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := live.Close(); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "previous.db")
			source, err := sql.Open("sqlite", file)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { source.Close() })
			if _, err := source.Exec(string(initial)); err != nil {
				t.Fatal(err)
			}
			if legacy {
				if _, err := source.Exec(`PRAGMA user_version=1`); err != nil {
					t.Fatal(err)
				}
			} else {
				driver, err := migratesqlite.WithInstance(source, &migratesqlite.Config{})
				if err != nil {
					t.Fatal(err)
				}
				if err := driver.SetVersion(1, false); err != nil {
					t.Fatal(err)
				}
			}
			seedRestore(t, source)
			if err := source.Close(); err != nil {
				t.Fatal(err)
			}
			if err := Restore(context.Background(), root, file); err != nil {
				t.Fatal(err)
			}
			restored := openRestoreTestDB(t, filepath.Join(root, "dados", "lab.db"))
			if legacy {
				requireRestoreCount(t, restored, `PRAGMA user_version`, 1)
				requireRestoreCount(t, restored, `SELECT count(*) FROM sqlite_schema WHERE name='schema_migrations'`, 0)
			} else {
				requireRestoreCount(t, restored, `SELECT version FROM schema_migrations`, 1)
			}
			requireRestoreCount(t, restored, `SELECT count(*) FROM projetos WHERE id='p'`, 1)
			requireRestoreCount(t, restored, `SELECT count(*) FROM sessoes`, 0)
		})
	}
}

func TestRestoreRejectsIntactIncompatibleBackup(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		setup string
		want  string
	}{
		{"incomplete schema", `DROP INDEX sessoes_usuario`, "esquema do banco incompatível"},
		{"unofficial table", `CREATE TABLE anotacoes (nota TEXT)`, "esquema do banco incompatível"},
		{"mislabeled past schema", `UPDATE schema_migrations SET version=1`, "esquema do banco incompatível"},
		{"foreign key violation", `PRAGMA foreign_keys=OFF; UPDATE sessoes SET usuario_id=2`, "relações inválidas"},
		{"dirty migration", `UPDATE schema_migrations SET dirty=1`, "meio de uma migração"},
		{"missing schema version", `DROP TABLE schema_migrations; PRAGMA user_version=0`, "banco sem versão de esquema reconhecida"},
		{"future schema", `UPDATE schema_migrations SET version=version+1`, database.ErrNewerDatabase.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, sourceRoot := t.TempDir(), t.TempDir()
			live, err := database.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			seedRestore(t, live.DB)
			if err := live.Close(); err != nil {
				t.Fatal(err)
			}
			source, err := database.Open(sourceRoot)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { source.Close() })
			seedRestore(t, source.DB)
			if _, err := source.DB.Exec(tc.setup); err != nil {
				t.Fatal(err)
			}
			if err := source.Close(); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(sourceRoot, "dados", "lab.db")
			if err := CheckIntegrity(ctx, file); err != nil {
				t.Fatalf("fixture should pass SQLite integrity check: %v", err)
			}
			if err := Restore(ctx, root, file); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("restore: got %v, want %q", err, tc.want)
			}
			current := openRestoreTestDB(t, filepath.Join(root, "dados", "lab.db"))
			requireRestoreCount(t, current, `SELECT count(*) FROM sessoes WHERE token_hash='fixture'`, 1)
			requireRestoreCount(t, current, `SELECT count(*) FROM backups`, 0)
			if _, err := os.Stat(filepath.Join(root, "dados", "backups")); !os.IsNotExist(err) {
				t.Fatalf("invalid backup touched the safety backup directory: %v", err)
			}
		})
	}
}
