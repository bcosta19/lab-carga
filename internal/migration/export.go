package migration

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/version"
)

type ExportOptions struct {
	IncludeTests bool
}

// Export streams a consistent SQLite snapshot and the selected data directories.
// The caller must pause application writers for the entire operation. An unsafe
// symlink or a file changed during copying fails the download.
func Export(ctx context.Context, root string, db *sql.DB, w io.Writer, opts ExportOptions) error {
	dataDir := filepath.Join(root, "dados")
	tmpDir, err := os.MkdirTemp(dataDir, ".exportar-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	snapshot := filepath.Join(tmpDir, "lab.db")
	if err := backup.Snapshot(ctx, db, snapshot); err != nil {
		return err
	}
	schema, err := prepareSnapshot(ctx, snapshot)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	m := Manifest{Format: FormatVersion, Version: version.Version, Commit: version.Commit, SchemaVersion: schema, CreatedAt: time.Now().UTC().Format(time.RFC3339), Host: host, IncludeTests: opts.IncludeTests, Parts: []string{PartDatabase}, Sizes: map[string]int64{PartDatabase: fileSize(snapshot)}}
	var parts []string
	for _, part := range dirParts {
		if testParts[part] && !opts.IncludeTests {
			continue
		}
		m.Parts = append(m.Parts, part)
		if part == partProjects {
			m.Sizes[part] = 0
			continue
		}
		parts = append(parts, part)
		m.Sizes[part] = dirSize(filepath.Join(dataDir, part))
	}
	manifest, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	dataRoot, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer dataRoot.Close()
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "manifesto.json", Mode: 0o600, Size: int64(len(manifest)), ModTime: time.Now(), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := tw.Write(manifest); err != nil {
		return err
	}
	if err := addFile(tw, snapshot, "lab.db"); err != nil {
		return err
	}
	for _, part := range parts {
		if err := addDir(ctx, tw, dataRoot, part); err != nil {
			return fmt.Errorf("exportar %s: %w", part, err)
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func prepareSnapshot(ctx context.Context, file string) (int, error) {
	db, err := openDB(file, "rw")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	// Session hashes are machine-local. Rebuild the snapshot so deleted
	// sessions and their indexes do not survive in unused pages.
	if _, err := db.ExecContext(ctx, "DELETE FROM sessoes"); err != nil {
		return 0, err
	}
	if _, err := db.ExecContext(ctx, "VACUUM"); err != nil {
		return 0, err
	}
	if err := checkpointDB(ctx, db); err != nil {
		return 0, err
	}
	return schemaVersion(ctx, db)
}

func addDir(ctx context.Context, tw *tar.Writer, dataRoot *os.Root, part string) error {
	info, err := dataRoot.Lstat(part)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s precisa ser um diretório, não um link ou arquivo", part)
	}
	root, err := dataRoot.OpenRoot(part)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		name := part
		if rel != "." {
			name += "/" + rel
		}
		switch {
		case d.IsDir():
			info, err := d.Info()
			if err != nil {
				return err
			}
			return tw.WriteHeader(&tar.Header{Name: name + "/", Mode: int64(info.Mode().Perm()), ModTime: info.ModTime(), Typeflag: tar.TypeDir})
		case d.Type()&fs.ModeSymlink != 0:
			target, err := root.Readlink(rel)
			if err != nil {
				return err
			}
			if !linkInside(name, target) {
				return fmt.Errorf("link simbólico %s aponta para fora da parte exportada ou tem destino não normalizado: %s", name, target)
			}
			return tw.WriteHeader(&tar.Header{Name: name, Linkname: target, Mode: 0o777, ModTime: time.Now(), Typeflag: tar.TypeSymlink})
		case d.Type().IsRegular():
			f, err := root.Open(rel)
			if err != nil {
				return err
			}
			defer f.Close()
			return writeFile(tw, f, name)
		}
		return nil // sockets, FIFOs, and devices do not travel
	})
}

func addFile(tw *tar.Writer, file, name string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeFile(tw, f, name)
}

func writeFile(tw *tar.Writer, f *os.File, name string) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s deixou de ser um arquivo regular durante a exportação", name)
	}
	mode := int64(info.Mode().Perm())
	if name == "lab.db" {
		mode = 0o600
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: info.Size(), ModTime: info.ModTime(), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := io.CopyN(tw, f, info.Size()); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}
