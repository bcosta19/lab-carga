package backup

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bcosta19/lab-carga/internal/database"

	_ "modernc.org/sqlite"
)

func dsn(file, mode string) (string, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "file", Path: abs}
	q := u.Query()
	q.Set("mode", mode)
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "trusted_schema(OFF)")
	q.Add("_pragma", "foreign_keys(ON)")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// CheckIntegrity validates the SQLite file in read-only mode.
func CheckIntegrity(ctx context.Context, file string) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("arquivo de banco inválido: %s", file)
	}
	addr, err := dsn(file, "ro")
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", addr)
	if err != nil {
		return err
	}
	defer db.Close()
	return checkIntegrity(ctx, db)
}

func checkIntegrity(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return err
		}
		count++
		if result != "ok" {
			return fmt.Errorf("integrity_check: %s", result)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("integrity_check não retornou ok")
	}
	return nil
}

func validateRestore(ctx context.Context, file string) error {
	addr, err := dsn(file, "ro")
	if err != nil {
		return err
	}
	// The private staging file is a standalone image; do not read or create WAL sidecars.
	db, err := sql.Open("sqlite", addr+"&immutable=1")
	if err != nil {
		return err
	}
	defer db.Close()
	if err := checkIntegrity(ctx, db); err != nil {
		return err
	}
	version, err := restoreVersion(ctx, db)
	if err != nil {
		return err
	}
	latest, err := database.LatestVersion()
	if err != nil {
		return err
	}
	if version > latest {
		return fmt.Errorf("%w (esquema %d; suportado até %d)", database.ErrNewerDatabase, version, latest)
	}
	if version < 1 {
		return fmt.Errorf("banco sem versão de esquema reconhecida")
	}
	if err := database.ValidateSchema(ctx, db, version); err != nil {
		return fmt.Errorf("esquema do banco incompatível: %w", err)
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("verificar chaves estrangeiras: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		return fmt.Errorf("o banco contém relações inválidas")
	}
	return rows.Err()
}

func restoreVersion(ctx context.Context, db *sql.DB) (int, error) {
	var modern bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name='schema_migrations')").Scan(&modern); err != nil {
		return 0, err
	}
	var version int
	if !modern {
		err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
		return version, err
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil {
		return 0, err
	}
	if count != 1 {
		return 0, fmt.Errorf("registro de versão do esquema inválido")
	}
	var dirty bool
	if err := db.QueryRowContext(ctx, "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil {
		return 0, err
	}
	if dirty {
		return 0, fmt.Errorf("o banco ficou no meio de uma migração (versão %d)", version)
	}
	return version, nil
}

func prepareRestored(ctx context.Context, db *sql.DB, safetyFile string, size int64, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessoes`); err != nil {
		return fmt.Errorf("limpar sessões do banco restaurado: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO backups (arquivo, tamanho, motivo, ok, erro, feito_em) VALUES (?, ?, 'antes-de-restaurar', 1, '', ?)`, safetyFile, size, now.Format(time.RFC3339)); err != nil {
		return fmt.Errorf("registrar backup no banco restaurado: %w", err)
	}
	return tx.Commit()
}

// Restore refuses the operation while the panel holds dados/painel.lock.
// Before replacing the database, it saves the current database in dados/backups.
// The copy must match its declared version, which is preserved for updater
// rollback. Sessions from the backup never become active in the restored DB.
func Restore(ctx context.Context, root, file string) error {
	operationMu.Lock()
	defer operationMu.Unlock()
	dataDir := filepath.Join(root, "dados")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dataDir, "painel.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("painel em execução ou trava indisponível: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	unlockState, err := database.LockState(root)
	if err != nil {
		return err
	}
	defer unlockState()
	if _, err := os.Lstat(filepath.Join(dataDir, "importacao", "aplicando.json")); err == nil {
		return fmt.Errorf("importação interrompida: inicie o painel para concluir a recuperação antes de restaurar")
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := CheckIntegrity(ctx, file); err != nil {
		return fmt.Errorf("arquivo de restauração inválido: %w", err)
	}
	src, err := os.Open(file)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(dataDir, ".restaurar-*.db")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err = io.Copy(tmp, src); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// Validate the exact staged bytes, read-only, before any SQL writes.
	if err := validateRestore(ctx, tmpName); err != nil {
		return fmt.Errorf("cópia para restauração inválida: %w", err)
	}
	current := filepath.Join(dataDir, "lab.db")
	addr, err := dsn(current, "rw")
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", addr)
	if err != nil {
		return err
	}
	defer db.Close()
	dir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	now := time.Now().UTC()
	safetyFile := filepath.Join(dir, "antes-de-restaurar-"+now.Format("20060102-150405")+".db")
	if err := Snapshot(ctx, db, safetyFile); err != nil {
		return fmt.Errorf("backup antes de restaurar: %w", err)
	}
	info, err := os.Stat(safetyFile)
	if err != nil {
		return err
	}
	targetDSN, err := dsn(tmpName, "rw")
	if err != nil {
		return err
	}
	restored, err := sql.Open("sqlite", targetDSN)
	if err != nil {
		return err
	}
	err = prepareRestored(ctx, restored, safetyFile, info.Size(), now)
	if err == nil {
		var busy, total, checkpointed int
		err = restored.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &total, &checkpointed)
		if err == nil && busy != 0 {
			err = fmt.Errorf("checkpoint do banco restaurado ocupado")
		}
	}
	if closeErr := restored.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("preparar banco restaurado: %w", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO backups (arquivo, tamanho, motivo, ok, erro, feito_em) VALUES (?, ?, 'antes-de-restaurar', 1, '', ?)`, safetyFile, info.Size(), now.Format(time.RFC3339)); err != nil {
		return fmt.Errorf("registrar backup antes de restaurar: %w", err)
	}
	var busy, total, checkpointed int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &total, &checkpointed); err != nil {
		return err
	}
	if busy != 0 {
		return fmt.Errorf("não foi possível concluir checkpoint do banco")
	}
	if err := db.Close(); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(current + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Rename(tmpName, current); err != nil {
		return fmt.Errorf("substituir banco: %w", err)
	}
	return nil
}
