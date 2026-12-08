// Package backup implements consistent SQLite backups and retention.
package backup

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Config controls backup frequency, retention, and destination.
type Config struct {
	Interval string `json:"intervalo"`
	Hourly   int    `json:"horarios"`
	Daily    int    `json:"diarios"`
	Weekly   int    `json:"semanais"`
	Target   string `json:"destino"`
}

// Default returns the default backup configuration when omitted in lab.json.
func Default() Config { return Config{Interval: "1h", Hourly: 24, Daily: 14, Weekly: 8} }

var operationMu sync.Mutex
var validNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func targetDir(root string, cfg Config) string {
	if cfg.Target == "" {
		return filepath.Join(root, "dados", "backups")
	}
	if filepath.IsAbs(cfg.Target) {
		return cfg.Target
	}
	return filepath.Join(root, cfg.Target)
}

// Create creates a backup copy, validates its integrity, and records the result in the database.
// An empty name indicates an automatic backup; names starting with pre- are retained separately.
func Create(ctx context.Context, db *sql.DB, root string, cfg Config, name string) (string, error) {
	return create(ctx, db, root, cfg, name, name == "")
}

// CreateManual creates a backup requested by an operator, with or without a custom name.
func CreateManual(ctx context.Context, db *sql.DB, root string, cfg Config, name string) (string, error) {
	return create(ctx, db, root, cfg, name, false)
}

func create(ctx context.Context, db *sql.DB, root string, cfg Config, name string, automatic bool) (string, error) {
	if name != "" && (!validNameRe.MatchString(name) || name == "." || name == "..") {
		return "", fmt.Errorf("nome de backup inválido: %q", name)
	}
	operationMu.Lock()
	defer operationMu.Unlock()
	reason := "manual"
	if automatic {
		reason = "automatico"
	} else if strings.HasPrefix(name, "pre-") {
		reason = name
	}
	now := time.Now().UTC()
	dir := targetDir(root, cfg)
	prefix := "lab-"
	if name != "" {
		prefix += name + "-"
	}
	base := filepath.Join(dir, prefix+now.Format("20060102-150405"))
	file := base + ".db"
	err := os.MkdirAll(dir, 0o755)
	var lock *os.File
	if err == nil {
		lock, err = lockTarget(ctx, dir)
	}
	if lock != nil {
		defer func() { syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); lock.Close() }()
	}
	if err == nil {
		for seq := 1; ; seq++ {
			_, statErr := os.Lstat(file)
			if os.IsNotExist(statErr) {
				break
			}
			if statErr != nil {
				err = statErr
				break
			}
			file = fmt.Sprintf("%s-%06d.db", base, seq)
		}
	}
	if err == nil {
		err = Snapshot(ctx, db, file)
	}
	var size int64
	if err == nil {
		var info os.FileInfo
		info, err = os.Stat(file)
		if err == nil {
			size = info.Size()
		}
	}
	msg := ""
	ok := 1
	if err != nil {
		msg = err.Error()
		ok = 0
	}
	_, recordErr := db.ExecContext(ctx, `INSERT INTO backups (arquivo, tamanho, motivo, ok, erro, feito_em) VALUES (?, ?, ?, ?, ?, ?)`, file, size, reason, ok, msg, now.Format(time.RFC3339))
	if err != nil {
		if recordErr != nil {
			return "", fmt.Errorf("backup: %v; registro: %w", err, recordErr)
		}
		return "", err
	}
	if recordErr != nil {
		return file, fmt.Errorf("registrar backup: %w", recordErr)
	}
	if err := retain(dir, cfg, now); err != nil {
		return file, fmt.Errorf("reter backups: %w", err)
	}
	return file, nil
}

func lockTarget(ctx context.Context, dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, ".backup.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Snapshot writes a consistent copy of db to file (VACUUM INTO) and validates its integrity.
func Snapshot(ctx context.Context, db *sql.DB, file string) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", file); err != nil {
		return fmt.Errorf("criar cópia: %w", err)
	}
	if err := CheckIntegrity(ctx, file); err != nil {
		_ = os.Remove(file)
		return fmt.Errorf("validar cópia: %w", err)
	}
	f, err = os.Open(file)
	if err != nil {
		return err
	}
	err = f.Sync()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(file))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Start runs a due backup on startup and checks again on each interval.
// The returned channel closes after ctx cancellation and completion of any active backup.
func Start(ctx context.Context, db *sql.DB, root string, cfg Config) <-chan struct{} {
	done := make(chan struct{})
	interval, err := time.ParseDuration(cfg.Interval)
	if err != nil || interval <= 0 {
		log.Printf("backup: intervalo inválido %q", cfg.Interval)
		close(done)
		return done
	}
	go func() {
		defer close(done)
		check := func() {
			var latest sql.NullString
			if err := db.QueryRowContext(ctx, `SELECT MAX(feito_em) FROM backups WHERE ok = 1`).Scan(&latest); err != nil {
				if ctx.Err() == nil {
					log.Printf("backup: consultar histórico: %v", err)
				}
				return
			}
			if latest.Valid {
				t, err := time.Parse(time.RFC3339, latest.String)
				if err == nil && time.Since(t) < interval {
					return
				}
			}
			if _, err := Create(ctx, db, root, cfg, ""); err != nil && ctx.Err() == nil {
				log.Printf("backup: %v", err)
			}
		}
		check()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check()
			}
		}
	}()
	return done
}

type existingCopy struct {
	path      string
	timestamp time.Time
	pre       bool
}

var autoNameRe = regexp.MustCompile(`^lab-(\d{8}-\d{6})(?:-\d+)?\.db$`)
var preNameRe = regexp.MustCompile(`^lab-pre-.+-(\d{8}-\d{6})(?:-\d+)?\.db$`)

func selectRetention(copies []existingCopy, cfg Config, now time.Time) []string {
	sort.Slice(copies, func(i, j int) bool {
		if copies[i].timestamp.Equal(copies[j].timestamp) {
			if len(copies[i].path) != len(copies[j].path) {
				return len(copies[i].path) > len(copies[j].path)
			}
			return copies[i].path > copies[j].path
		}
		return copies[i].timestamp.After(copies[j].timestamp)
	})
	hours, days, weeks := map[string]bool{}, map[string]bool{}, map[string]bool{}
	preCount := 0
	var remove []string
	for _, c := range copies {
		if c.pre {
			preCount++
			if preCount > 10 {
				remove = append(remove, c.path)
			}
			continue
		}
		t := c.timestamp.UTC()
		year, week := t.ISOWeek()
		hour, day, wk := t.Format("2006010215"), t.Format("20060102"), fmt.Sprintf("%04d-%02d", year, week)
		keep := false
		if len(hours) < cfg.Hourly && !hours[hour] {
			hours[hour] = true
			keep = true
		}
		if cfg.Daily > 0 && !t.After(now) && !t.Before(now.AddDate(0, 0, -cfg.Daily)) && !days[day] {
			days[day] = true
			keep = true
		}
		if cfg.Weekly > 0 && !t.After(now) && !t.Before(now.AddDate(0, 0, -7*cfg.Weekly)) && !weeks[wk] {
			weeks[wk] = true
			keep = true
		}
		if !keep {
			remove = append(remove, c.path)
		}
	}
	return remove
}

func retain(dir string, cfg Config, now time.Time) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var copies []existingCopy
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		m := autoNameRe.FindStringSubmatch(entry.Name())
		pre := false
		if m == nil {
			m = preNameRe.FindStringSubmatch(entry.Name())
			pre = m != nil
		}
		if m == nil {
			continue
		}
		t, err := time.Parse("20060102-150405", m[1])
		if err != nil {
			continue
		}
		copies = append(copies, existingCopy{filepath.Join(dir, entry.Name()), t, pre})
	}
	for _, path := range selectRetention(copies, cfg, now) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
