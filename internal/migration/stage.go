package migration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/database"
	"github.com/bcosta19/lab-carga/internal/lab"
)

// diskReserve stays free while a bundle is extracted.
const diskReserve = 1 << 30
const maxManifestBytes = 1 << 20
const maxArchiveEntries = 1_000_000

var stageMu sync.Mutex

// Stage validates and extracts a bundle without changing the data in use.
func Stage(ctx context.Context, root string, r io.Reader) (*Pending, error) {
	return stage(ctx, root, r, true)
}

// StageWithNetworkRepos stages a panel import. The network policy follows the
// pending state, so the database can be checked again before promotion.
func StageWithNetworkRepos(ctx context.Context, root string, r io.Reader) (*Pending, error) {
	return stage(ctx, root, r, false)
}

func stage(ctx context.Context, root string, r io.Reader, allowLocalRepos bool) (*Pending, error) {
	if !stageMu.TryLock() {
		return nil, ErrBusy
	}
	defer stageMu.Unlock()
	dir := importDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	previous, err := PendingImport(root)
	if err != nil {
		return nil, err
	}
	if exists(journalFile(root)) || (previous != nil && previous.Confirmed) {
		return nil, ErrBusy
	}
	removeStaleStaging(dir, previous)
	limit, err := availableSpace(dir)
	if err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(dir, "staging-"+time.Now().UTC().Format("20060102-150405")+"-")
	if err != nil {
		return nil, err
	}
	p, err := extract(ctx, staging, r, limit, allowLocalRepos)
	if err != nil {
		os.RemoveAll(staging)
		return nil, err
	}
	p.Dir = filepath.Base(staging)
	p.StagedAt = time.Now().UTC().Format(time.RFC3339)
	if err := writeJSON(pendingFile(root), p); err != nil {
		// The rename may have succeeded before a directory fsync failed. Keep
		// the staged data rather than leaving a pending record pointing nowhere.
		return nil, err
	}
	if previous != nil && previous.Dir != p.Dir {
		os.RemoveAll(filepath.Join(dir, previous.Dir))
	}
	return p, nil
}

func availableSpace(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	if st.Files > 0 && st.Ffree < 1024 {
		return 0, errors.New("inodes insuficientes para receber a importação")
	}
	return int64(st.Bavail)*int64(st.Bsize) - diskReserve, nil
}

func removeStaleStaging(dir string, keep *Pending) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "staging-") && (keep == nil || keep.Dir != e.Name()) {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

func validateManifest(m Manifest) error {
	if m.Format > FormatVersion {
		return invalid("exportado por uma versão mais nova do lab-carga (%s, formato %d); atualize esta instalação antes de importar", m.Version, m.Format)
	}
	if m.Format != FormatVersion {
		return invalid("formato %d desconhecido", m.Format)
	}
	if m.SchemaVersion < 1 {
		return invalid("versão do esquema ausente no manifesto")
	}
	expected := map[string]bool{PartDatabase: true}
	for _, part := range dirParts {
		if !testParts[part] || m.IncludeTests {
			expected[part] = true
		}
	}
	if len(m.Parts) != len(expected) || len(m.Sizes) != len(expected) {
		return invalid("partes ou tamanhos do manifesto incompletos")
	}
	seen := make(map[string]bool, len(m.Parts))
	for _, part := range m.Parts {
		if !expected[part] || seen[part] {
			return invalid("parte inesperada ou repetida no manifesto: %s", part)
		}
		size, ok := m.Sizes[part]
		if !ok || size < 0 {
			return invalid("tamanho inválido para %s", part)
		}
		seen[part] = true
	}
	return nil
}

func extract(ctx context.Context, staging string, r io.Reader, limit int64, allowLocalRepos bool) (*Pending, error) {
	if limit <= 0 {
		return nil, errors.New("espaço em disco insuficiente para receber a importação")
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, invalid("o arquivo não é um .tar.gz exportado pelo lab-carga")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "manifesto.json" || hdr.Typeflag != tar.TypeReg || hdr.Size <= 0 || hdr.Size > maxManifestBytes {
		return nil, invalid("o arquivo não começa com manifesto.json; use um arquivo exportado pelo lab-carga")
	}
	data, err := io.ReadAll(tr)
	if err != nil {
		return nil, invalid("manifesto.json incompleto: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, invalid("manifesto.json ilegível: %v", err)
	}
	if err := validateManifest(m); err != nil {
		return nil, err
	}
	var announced int64
	for _, size := range m.Sizes {
		if size > math.MaxInt64-announced {
			return nil, invalid("soma dos tamanhos inválida")
		}
		announced += size
	}
	if announced > limit {
		return nil, fmt.Errorf("espaço em disco insuficiente: a importação precisa de %d MB e há %d MB livres além da reserva de 1 GB", announced>>20, limit>>20)
	}

	var written int64
	hasDB := false
	seen := map[string]byte{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, invalid("arquivo corrompido ou incompleto: %v", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(seen) >= maxArchiveEntries {
			return nil, invalid("o arquivo ultrapassa o limite de %d entradas", maxArchiveEntries)
		}
		name, err := entryName(hdr.Name)
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(hdr.Name, "/") && hdr.Typeflag != tar.TypeDir {
			return nil, invalid("barra final em entrada que não é diretório: %s", hdr.Name)
		}
		if _, ok := seen[name]; ok {
			return nil, invalid("entrada repetida: %s", hdr.Name)
		}
		top, _, _ := strings.Cut(name, "/")
		if name == "lab.db" {
			if hasDB || hdr.Typeflag != tar.TypeReg {
				return nil, invalid("lab.db repetido ou que não é um arquivo")
			}
			hasDB = true
		} else if !slices.Contains(dirParts, top) || !slices.Contains(m.Parts, top) || (name == top && hdr.Typeflag != tar.TypeDir) {
			return nil, invalid("entrada inesperada: %s", hdr.Name)
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if kind, ok := seen[dir]; ok && kind != tar.TypeDir {
				return nil, invalid("%s passa por um arquivo ou link simbólico", hdr.Name)
			}
		}
		// Account for filesystem metadata as well as content; zero-byte entries
		// must not bypass the reserve or exhaust all inodes.
		overhead := int64(strings.Count(name, "/")+1) * 4096
		if written > limit-overhead || hdr.Size < 0 || hdr.Size > limit-written-overhead {
			return nil, errors.New("espaço em disco insuficiente para extrair a importação")
		}
		if top != partProjects {
			free, err := availableSpace(staging)
			if err != nil {
				return nil, err
			}
			if hdr.Size > free-overhead {
				return nil, errors.New("espaço em disco insuficiente para extrair a importação")
			}
		}
		written += hdr.Size + overhead
		dest := filepath.Join(staging, filepath.FromSlash(name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if top == partProjects {
				break
			}
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return nil, invalid("diretório inválido %s: %v", hdr.Name, err)
			}
			if err := os.Chmod(dest, importedMode(os.FileMode(hdr.Mode), true)); err != nil {
				return nil, err
			}
		case tar.TypeReg:
			if top == partProjects {
				break
			}
			if err := extractFile(ctx, tr, dest, hdr); err != nil {
				return nil, err
			}
		case tar.TypeSymlink:
			if !linkInside(name, hdr.Linkname) {
				return nil, invalid("o link simbólico %s aponta para fora de %s/", hdr.Name, top)
			}
			if top == partProjects {
				break
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return nil, err
			}
			if err := os.Symlink(hdr.Linkname, dest); err != nil {
				return nil, invalid("link inválido %s: %v", hdr.Name, err)
			}
		default:
			return nil, invalid("%s não é arquivo, diretório nem link simbólico", hdr.Name)
		}
		seen[name] = hdr.Typeflag
	}
	// tar EOF precedes the gzip footer. Read it too, otherwise a truncated
	// download or a failed gzip checksum could be accepted as a valid bundle.
	buf := make([]byte, 32*1024)
	tailBytes := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := gz.Read(buf)
		tailBytes += n
		if tailBytes > maxManifestBytes {
			return nil, invalid("preenchimento excessivo depois do arquivo tar")
		}
		if len(bytes.Trim(buf[:n], "\x00")) != 0 {
			return nil, invalid("conteúdo inesperado depois do arquivo tar")
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, invalid("arquivo gzip corrompido ou incompleto: %v", err)
		}
	}
	if !hasDB {
		return nil, invalid("o arquivo não tem lab.db")
	}
	m.Sizes[partProjects] = 0
	p := &Pending{Manifest: m, AllowLocalRepos: allowLocalRepos}
	if err := inspectDB(ctx, filepath.Join(staging, "lab.db"), p); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(staging, "manifesto.json"), p.Manifest); err != nil {
		return nil, err
	}
	if err := syncTree(staging); err != nil {
		return nil, err
	}
	return p, nil
}

func entryName(name string) (string, error) {
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.ContainsAny(trimmed, "\\\x00") || path.Clean(trimmed) != trimmed || trimmed == "." || trimmed == ".." || strings.HasPrefix(trimmed, "../") {
		return "", invalid("caminho não permitido: %q", name)
	}
	return trimmed, nil
}

// Relative symlinks may stay within their own part, never across parts. Clean
// targets only permit '..' at the start, avoiding traversal through other links.
func linkInside(name, target string) bool {
	if target == "" || filepath.IsAbs(target) || strings.ContainsAny(target, "\\\x00") || path.Clean(target) != target {
		return false
	}
	depth := strings.Count(name, "/")
	for _, part := range strings.Split(target, "/") {
		if part != ".." {
			break
		}
		depth--
	}
	return depth >= 1
}

// Imported entries must remain accessible to the lab owner and cannot grant
// writes to other users or carry special Unix permission bits.
func importedMode(mode os.FileMode, dir bool) os.FileMode {
	owner := os.FileMode(0o600)
	if dir {
		owner = 0o700
	}
	return owner | mode&0o155
}

func extractFile(ctx context.Context, r io.Reader, dest string, hdr *tar.Header) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	mode := importedMode(os.FileMode(hdr.Mode), false)
	if hdr.Name == "lab.db" {
		mode = 0o600
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return invalid("entrada repetida: %s", hdr.Name)
		}
		return err
	}
	_, err = io.CopyN(&spaceWriter{ctx: ctx, file: f}, r, hdr.Size)
	if err == nil {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return invalid("arquivo corrompido ou incompleto (%s): %v", hdr.Name, err)
	}
	return os.Chtimes(dest, hdr.ModTime, hdr.ModTime)
}

type spaceWriter struct {
	ctx  context.Context
	file *os.File
}

func (w *spaceWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	free, err := availableSpace(filepath.Dir(w.file.Name()))
	if err != nil {
		return 0, err
	}
	if int64(len(data)) > free {
		return 0, errors.New("espaço em disco insuficiente; preservada a reserva de 1 GB")
	}
	return w.file.Write(data)
}

// inspectDB validates the declared schema before upgrading only the staged copy.
// Nothing unsupported reaches the live database, even on an older installation.
func inspectDB(ctx context.Context, file string, p *Pending) error {
	if err := backup.CheckIntegrity(ctx, file); err != nil {
		return invalid("banco do arquivo corrompido: %v", err)
	}
	db, err := openDB(file, "rw")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema, err := schemaVersion(ctx, db)
	if err != nil {
		return err
	}
	latest, err := database.LatestVersion()
	if err != nil {
		return err
	}
	if schema > latest {
		return invalid("%v (esquema %d; esta versão vai até o %d): atualize o lab-carga desta máquina antes de importar", database.ErrNewerDatabase, schema, latest)
	}
	if schema != p.Manifest.SchemaVersion {
		return invalid("versão do banco (%d) diferente da anunciada no manifesto (%d)", schema, p.Manifest.SchemaVersion)
	}
	if err := database.ValidateSchema(ctx, db, schema); err != nil {
		return invalid("esquema do banco incompatível: %v", err)
	}
	if err := (&database.DB{DB: db}).Migrate(); err != nil {
		return invalid("não foi possível atualizar o banco importado: %v", err)
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return invalid("relações do banco inválidas: %v", err)
	}
	broken := rows.Next()
	err = rows.Err()
	rows.Close()
	if err != nil || broken {
		return invalid("o banco contém relações inválidas: %v", err)
	}
	if err := validateRecords(ctx, db, p.AllowLocalRepos); err != nil {
		return err
	}
	p.Manifest.SchemaVersion = latest
	for table, dest := range map[string]*int{"usuarios": &p.Users, "projetos": &p.Projects, "execucoes": &p.Runs} {
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(dest); err != nil {
			return invalid("banco do arquivo sem a tabela %s: %v", table, err)
		}
	}
	return checkpointDB(ctx, db)
}

func validateRecords(ctx context.Context, db *sql.DB, allowLocalRepos bool) error {
	for _, table := range []string{"projetos", "envios", "execucoes"} {
		rows, err := db.QueryContext(ctx, "SELECT id,dados FROM "+table)
		if err != nil {
			return invalid("registros de %s ilegíveis: %v", table, err)
		}
		for rows.Next() {
			var id string
			var data []byte
			if err := rows.Scan(&id, &data); err != nil {
				rows.Close()
				return invalid("registro de %s ilegível: %v", table, err)
			}
			var value any
			switch table {
			case "projetos":
				value = new(lab.Project)
			case "envios":
				value = new(lab.Upload)
			case "execucoes":
				value = new(lab.Run)
			}
			var key struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(data, value); err != nil {
				rows.Close()
				return invalid("JSON incompatível em %s/%s: %v", table, id, err)
			}
			if err := json.Unmarshal(data, &key); err != nil || key.ID != id || !validRecordID(id) {
				rows.Close()
				return invalid("identificador incompatível em %s/%s", table, id)
			}
			if project, ok := value.(*lab.Project); ok && !allowLocalRepos {
				if err := lab.ValidateNetworkRepo(project.Repo); err != nil {
					rows.Close()
					return invalid("repositório do projeto %s não permitido: %v", id, err)
				}
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return invalid("registros de %s ilegíveis: %v", table, err)
		}
	}
	var invalidReports int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM relatorios WHERE NOT json_valid(dados)").Scan(&invalidReports); err != nil || invalidReports != 0 {
		return invalid("relatórios com JSON inválido")
	}
	return nil
}

func validRecordID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\\x00")
}
