package migration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/database"
	"github.com/bcosta19/lab-carga/internal/lab"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		file := filepath.Join(root, "dados", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func openLab(t *testing.T, root string) *database.DB {
	t.Helper()
	db, err := database.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func exec(t *testing.T, db *database.DB, queries ...string) {
	t.Helper()
	for _, q := range queries {
		if _, err := db.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

const now = "2026-11-12T10:00:00Z"

// sourceLab builds a lab with two users, one project, one run, and files in every part.
func sourceLab(t *testing.T) (string, *database.DB) {
	root := t.TempDir()
	db := openLab(t, root)
	t.Cleanup(func() { db.Close() })
	exec(t, db,
		`INSERT INTO usuarios (login, nome, senha_hash, papel, criado_em, atualizado_em) VALUES ('ana', 'Ana', 'h1', 'admin', '`+now+`', '`+now+`'), ('bia', 'Bia', 'h2', 'dev', '`+now+`', '`+now+`')`,
		`INSERT INTO projetos (id, dados, criado_em, atualizado_em) VALUES ('loja', '{"id":"loja","nome":"Loja","repo":"https://github.com/example/loja.git","commit":"abc","envio":"e1"}', '`+now+`', '`+now+`')`,
		`INSERT INTO envios (id,projeto,commit_sha,dados,criado_em) VALUES ('e1','Loja','abc','{"id":"e1","repositorio":"loja","commit":"abc"}','`+now+`')`,
		`INSERT INTO execucoes (id, envio, status, dados, criada_em) VALUES ('r1', 'e1', 'concluida', '{"id":"r1"}', '`+now+`')`,
		`INSERT INTO backups (arquivo, tamanho, motivo, ok, feito_em) VALUES ('/outra/maquina/lab.db', 1, 'automatico', 1, '`+now+`')`,
	)
	writeFiles(t, root, map[string]string{
		"projetos/loja/repo/config":      "[core]\n\tbare = true\n",
		"relatos/1/print.png":            "png",
		"artefatos/notas.md":             "notas",
		"envios/e1/codigo/artisan":       "php",
		"execucoes/r1/relatorio.json":    "{}",
		"backups/lab-20261112-100000.db": "não vai",
		"runtime/k6.sh":                  "não vai",
		"trabalho/r1/x":                  "não vai",
		"interno.json":                   `{"token":"segredo"}`,
		"painel.log":                     "não vai",
	})
	if err := os.Symlink("../storage", filepath.Join(root, "dados", "envios", "e1", "codigo", "public")); err != nil {
		t.Fatal(err)
	}
	return root, db
}

// targetLab is a fresh install: its own admin and data that the import replaces.
func targetLab(t *testing.T) string {
	root := t.TempDir()
	db := openLab(t, root)
	exec(t, db, `INSERT INTO usuarios (login, nome, senha_hash, papel, criado_em, atualizado_em) VALUES ('novo', 'Admin novo', 'h', 'admin', '`+now+`', '`+now+`')`)
	db.Close()
	writeFiles(t, root, map[string]string{
		"projetos/antigo/HEAD": "antigo",
		"envios/antigo/x":      "antigo",
		"execucoes/antiga/log": "antigo",
		"interno.json":         `{"token":"local"}`,
	})
	return root
}

func archiveNames(t *testing.T, data []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, hdr.Name)
	}
}

func count(t *testing.T, db *database.DB, query string) int {
	t.Helper()
	var n int
	if err := db.DB.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestExportStageApplyRoundTrip(t *testing.T) {
	for _, includeTests := range []bool{true, false} {
		t.Run(map[bool]string{true: "com testes", false: "sem testes"}[includeTests], func(t *testing.T) {
			ctx := context.Background()
			src, srcDB := sourceLab(t)
			if got := Sizes(src)[partProjects]; got != 0 {
				t.Fatalf("reported exported repository size = %d", got)
			}
			var buf bytes.Buffer
			if err := Export(ctx, src, srcDB.DB, &buf, ExportOptions{IncludeTests: includeTests}); err != nil {
				t.Fatal(err)
			}
			names := archiveNames(t, buf.Bytes())
			if names[0] != "manifesto.json" || names[1] != "lab.db" {
				t.Fatalf("unexpected order: %v", names[:2])
			}
			for _, name := range names {
				for _, excluded := range []string{partProjects, "backups", "runtime", "trabalho", "interno.json", "painel.log", "painel.lock", "lab.lock", "lab.db-wal"} {
					if name == excluded || strings.HasPrefix(name, excluded+"/") {
						t.Fatalf("%s should not be exported", name)
					}
				}
				if !includeTests && (strings.HasPrefix(name, "envios/") || strings.HasPrefix(name, "execucoes/")) {
					t.Fatalf("%s exported without incluir_testes", name)
				}
			}

			dst := targetLab(t)
			p, err := StageWithNetworkRepos(ctx, dst, bytes.NewReader(buf.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if p.Users != 2 || p.Projects != 1 || p.Runs != 1 || p.Manifest.IncludeTests != includeTests || p.Manifest.Format != FormatVersion {
				t.Fatalf("unexpected summary: %+v", p)
			}
			if o, err := ApplyPending(ctx, dst); err != nil || o != nil {
				t.Fatalf("unconfirmed import applied: %+v %v", o, err)
			}
			if err := Confirm(dst); err != nil {
				t.Fatal(err)
			}
			o, err := ApplyPending(ctx, dst)
			if err != nil || o == nil || !o.OK {
				t.Fatalf("apply: %+v %v", o, err)
			}
			checkApplied(t, dst, o, includeTests)
		})
	}
}

func checkApplied(t *testing.T, dst string, o *Outcome, includeTests bool) {
	t.Helper()
	if exists(journalFile(dst)) {
		initialized, err := lab.LoadLab(dst)
		if err != nil {
			t.Fatal(err)
		}
		if err := initialized.Close(); err != nil {
			t.Fatal(err)
		}
		if err := CompletePending(dst); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	data := filepath.Join(dst, "dados")
	db := openLab(t, dst)
	defer db.Close()
	if n := count(t, db, "SELECT count(*) FROM usuarios WHERE login IN ('ana','bia')"); n != 2 {
		t.Fatalf("imported users: %d", n)
	}
	if n := count(t, db, "SELECT count(*) FROM usuarios WHERE login = 'novo'"); n != 0 {
		t.Fatal("previous user still present")
	}
	if count(t, db, "SELECT count(*) FROM projetos WHERE id='loja'") != 1 || count(t, db, "SELECT count(*) FROM execucoes WHERE id='r1'") != 1 {
		t.Fatal("projects or runs missing")
	}
	if count(t, db, `SELECT count(*) FROM projetos WHERE id='loja' AND json_extract(dados,'$.nome')='Loja' AND json_extract(dados,'$.repo')='https://github.com/example/loja.git' AND json_extract(dados,'$.commit')='abc'`) != 1 {
		t.Fatal("project metadata changed")
	}
	if n := count(t, db, "SELECT count(*) FROM backups WHERE motivo='antes-de-importar' AND arquivo='"+o.SafetyBackup+"'"); n != 1 || count(t, db, "SELECT count(*) FROM backups") != 1 {
		t.Fatal("backup history should hold only the safety copy")
	}
	if got := count(t, db, "SELECT count(*) FROM envios"); (got == 1) != includeTests {
		t.Fatalf("upload metadata count=%d with incluir_testes=%v", got, includeTests)
	}
	var upload string
	if err := db.DB.QueryRow("SELECT coalesce(json_extract(dados,'$.envio'),'') FROM projetos WHERE id='loja'").Scan(&upload); err != nil || (upload == "e1") != includeTests {
		t.Fatalf("project upload=%q with incluir_testes=%v: %v", upload, includeTests, err)
	}
	if err := backup.CheckIntegrity(ctx, o.SafetyBackup); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(o.SafetyBackup), "antes-de-importar-") || filepath.Dir(o.SafetyBackup) != filepath.Join(data, "backups") {
		t.Fatalf("safety backup in %s", o.SafetyBackup)
	}
	safety := openLabFile(t, o.SafetyBackup)
	defer safety.Close()
	var login string
	if err := safety.QueryRow("SELECT login FROM usuarios").Scan(&login); err != nil || login != "novo" {
		t.Fatalf("safety backup holds %q: %v", login, err)
	}
	for _, file := range []string{"relatos/1/print.png", "artefatos/notas.md"} {
		if !exists(filepath.Join(data, file)) {
			t.Fatalf("%s missing", file)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(data, partProjects, "loja")); err != nil || len(entries) != 0 {
		t.Fatalf("project directory not ready for a fresh clone: %v %v", entries, err)
	}
	for _, file := range []string{"envios/e1/codigo/artisan", "execucoes/r1/relatorio.json"} {
		if exists(filepath.Join(data, file)) != includeTests {
			t.Fatalf("%s present=%v with incluir_testes=%v", file, !includeTests, includeTests)
		}
	}
	if includeTests {
		if target, err := os.Readlink(filepath.Join(data, "envios/e1/codigo/public")); err != nil || target != "../storage" {
			t.Fatalf("symlink: %q %v", target, err)
		}
	}
	for _, file := range []string{"projetos/antigo", "envios/antigo", "execucoes/antiga", "runtime/k6.sh", "trabalho/r1"} {
		if exists(filepath.Join(data, file)) {
			t.Fatalf("%s should not be in use", file)
		}
	}
	for _, file := range []string{"projetos/antigo/HEAD", "envios/antigo/x", "execucoes/antiga/log", "lab.db"} {
		if !exists(filepath.Join(o.PreviousDir, file)) {
			t.Fatalf("previous %s not kept", file)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(data, "interno.json")); string(b) != `{"token":"local"}` {
		t.Fatalf("interno.json replaced: %s", b)
	}
	for _, file := range []string{pendingFile(dst), journalFile(dst), filepath.Join(importDir(dst), o.Import.Dir)} {
		if exists(file) {
			t.Fatalf("%s left behind", file)
		}
	}
	if last, err := LastOutcome(dst); err != nil || last == nil || !last.OK {
		t.Fatalf("last outcome: %+v %v", last, err)
	}
}

func openLabFile(t *testing.T, file string) *sql.DB {
	t.Helper()
	db, err := openDB(file, "ro")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

type entry struct {
	name, link string
	kind       byte
	body       string
	mode       int64
}

// bundle builds a .tar.gz with a manifest for projetos and the given entries.
func bundle(t *testing.T, m Manifest, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	manifest, _ := json.Marshal(m)
	entries = append([]entry{{name: "manifesto.json", kind: tar.TypeReg, body: string(manifest)}}, entries...)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Linkname: e.link, Typeflag: e.kind, Mode: 0o644, Size: int64(len(e.body)), ModTime: time.Now()}
		if e.mode != 0 {
			hdr.Mode = e.mode
		}
		if e.kind != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func manifest() Manifest {
	latest, err := database.LatestVersion()
	if err != nil {
		panic(err)
	}
	return Manifest{Format: FormatVersion, SchemaVersion: latest, Parts: []string{PartDatabase, "projetos", "relatos", "artefatos"}, Sizes: map[string]int64{PartDatabase: 0, "projetos": 0, "relatos": 0, "artefatos": 0}}
}

func TestStageRejectsUnsafeEntries(t *testing.T) {
	cases := map[string][]entry{
		"subir diretório":         {{name: "../fora", kind: tar.TypeReg, body: "x"}},
		"subir dentro da parte":   {{name: "projetos/../../fora", kind: tar.TypeReg, body: "x"}},
		"caminho absoluto":        {{name: "/tmp/fora", kind: tar.TypeReg, body: "x"}},
		"parte desconhecida":      {{name: "backups/lab.db", kind: tar.TypeReg, body: "x"}},
		"parte fora do manifesto": {{name: "envios/1.png", kind: tar.TypeReg, body: "x"}},
		"link para fora":          {{name: "projetos/l", link: "../../etc", kind: tar.TypeSymlink}},
		"link absoluto":           {{name: "projetos/l", link: "/etc", kind: tar.TypeSymlink}},
		"link para outra parte":   {{name: "projetos/l", link: "../envios", kind: tar.TypeSymlink}},
		"link não normalizado":    {{name: "projetos/a/l", link: "d/../..", kind: tar.TypeSymlink}},
		"escrita por link": {
			{name: "projetos/l", link: "a", kind: tar.TypeSymlink},
			{name: "projetos/l/x", kind: tar.TypeReg, body: "x"},
		},
		"hardlink":         {{name: "projetos/h", link: "projetos/x", kind: tar.TypeLink}},
		"fifo":             {{name: "projetos/f", kind: tar.TypeFifo}},
		"entrada repetida": {{name: "projetos/x", kind: tar.TypeReg, body: "1"}, {name: "projetos/x", kind: tar.TypeReg, body: "2"}},
		"sem banco":        {{name: "projetos/x", kind: tar.TypeReg, body: "x"}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			_, err := Stage(context.Background(), root, bytes.NewReader(bundle(t, manifest(), entries...)))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
			if exists(filepath.Join(root, "fora")) || exists(filepath.Join(root, "dados", "fora")) || exists(pendingFile(root)) {
				t.Fatal("rejected bundle left files behind")
			}
			left, _ := filepath.Glob(filepath.Join(importDir(root), "staging-*"))
			if len(left) != 0 {
				t.Fatalf("staging not removed: %v", left)
			}
		})
	}
	if _, err := Stage(context.Background(), t.TempDir(), strings.NewReader("não é gzip")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-gzip accepted: %v", err)
	}
}

func TestStageAcceptsLinkInsidePart(t *testing.T) {
	db := dbBytes(t, nil)
	root := t.TempDir()
	p, err := Stage(context.Background(), root, bytes.NewReader(bundle(t, manifest(),
		entry{name: "lab.db", kind: tar.TypeReg, body: string(db)},
		entry{name: "artefatos/e1/codigo/public/storage", link: "../storage/app", kind: tar.TypeSymlink},
	)))
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(importDir(root), p.Dir, "artefatos/e1/codigo/public/storage")); err != nil || target != "../storage/app" {
		t.Fatalf("internal symlink was not staged: %q %v", target, err)
	}
}

// dbBytes returns a migrated database file, changed by the given queries.
func dbBytes(t *testing.T, queries []string) []byte {
	t.Helper()
	root := t.TempDir()
	db := openLab(t, root)
	exec(t, db, queries...)
	db.Close()
	b, err := os.ReadFile(filepath.Join(root, "dados", "lab.db"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStageRejectsNewerVersions(t *testing.T) {
	db := dbBytes(t, []string{"UPDATE schema_migrations SET version = 999"})
	root := t.TempDir()
	_, err := Stage(context.Background(), root, bytes.NewReader(bundle(t, manifest(), entry{name: "lab.db", kind: tar.TypeReg, body: string(db)})))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "mais nova") {
		t.Fatalf("newer schema accepted: %v", err)
	}
	if exists(pendingFile(root)) {
		t.Fatal("newer schema staged")
	}
	m := manifest()
	m.Format = FormatVersion + 1
	if _, err := Stage(context.Background(), root, bytes.NewReader(bundle(t, m))); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "mais nova") {
		t.Fatalf("newer format accepted: %v", err)
	}
}

func TestImportRefusedWhilePanelRuns(t *testing.T) {
	src, srcDB := sourceLab(t)
	file := filepath.Join(t.TempDir(), "estado.tar.gz")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := Export(context.Background(), src, srcDB.DB, f, ExportOptions{IncludeTests: true}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	dst := targetLab(t)
	unlock, err := lockPanel(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Import(context.Background(), dst, file); err == nil || !strings.Contains(err.Error(), "painel em execução") {
		t.Fatalf("import while the panel runs: %v", err)
	}
	if exists(importDir(dst)) {
		t.Fatal("import touched the data while refused")
	}
	unlock()
	o, err := Import(context.Background(), dst, file)
	if err != nil {
		t.Fatal(err)
	}
	checkApplied(t, dst, o, true)
}

// A crash in the middle of the swap is completed at the next startup.
func TestApplyResumesInterruptedSwap(t *testing.T) {
	ctx := context.Background()
	src, srcDB := sourceLab(t)
	var buf bytes.Buffer
	if err := Export(ctx, src, srcDB.DB, &buf, ExportOptions{IncludeTests: true}); err != nil {
		t.Fatal(err)
	}
	dst := targetLab(t)
	p, err := Stage(ctx, dst, &buf)
	if err != nil {
		t.Fatal(err)
	}
	j, err := prepare(ctx, dst, p)
	if err != nil {
		t.Fatal(err)
	}
	// Persist four moves, then crash after the next rename but before persisting
	// its progress. The recovery must recognize that rename exactly once.
	for j.Completed < 4 {
		if err := performMove(dst, j.Moves[j.Completed]); err != nil {
			t.Fatal(err)
		}
		j.Completed++
		if err := writeJSON(journalFile(dst), j); err != nil {
			t.Fatal(err)
		}
	}
	if err := performMove(dst, j.Moves[j.Completed]); err != nil {
		t.Fatal(err)
	}
	o, err := ApplyPending(ctx, dst)
	if err != nil || o == nil || !o.OK {
		t.Fatalf("resume: %+v %v", o, err)
	}
	checkApplied(t, dst, o, true)
	if o, err := ApplyPending(ctx, dst); o != nil || err != nil {
		t.Fatalf("second apply: %+v %v", o, err)
	}
}

func TestCancelPending(t *testing.T) {
	ctx := context.Background()
	src, srcDB := sourceLab(t)
	var buf bytes.Buffer
	if err := Export(ctx, src, srcDB.DB, &buf, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	dst := targetLab(t)
	p, err := Stage(ctx, dst, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if err := CancelPending(dst); err != nil {
		t.Fatal(err)
	}
	if exists(pendingFile(dst)) || exists(filepath.Join(importDir(dst), p.Dir)) {
		t.Fatal("cancel left the staged import")
	}
	if err := Confirm(dst); !errors.Is(err, ErrNoPending) {
		t.Fatalf("confirm without pending: %v", err)
	}
}
