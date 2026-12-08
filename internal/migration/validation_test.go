package migration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bcosta19/lab-carga/internal/database"
	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestStageRejectsInvalidManifests(t *testing.T) {
	cases := map[string]func(*Manifest){
		"parte repetida":       func(m *Manifest) { m.Parts[1] = PartDatabase },
		"tamanho negativo":     func(m *Manifest) { m.Sizes[PartDatabase] = -1 },
		"soma excedida":        func(m *Manifest) { m.Sizes[PartDatabase] = math.MaxInt64; m.Sizes["projetos"] = 1 },
		"tamanho desconhecido": func(m *Manifest) { m.Sizes["segredo"] = 1 },
		"testes sem partes":    func(m *Manifest) { m.IncludeTests = true },
		"esquema ausente":      func(m *Manifest) { m.SchemaVersion = 0 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			m := manifest()
			change(&m)
			if _, err := Stage(context.Background(), t.TempDir(), bytes.NewReader(bundle(t, m))); !errors.Is(err, ErrInvalid) {
				t.Fatalf("invalid manifest accepted: %v", err)
			}
		})
	}
}

func TestStageRejectsIncompatibleDatabases(t *testing.T) {
	cases := map[string][]string{
		"tabela ausente":              {"DROP TABLE backups"},
		"coluna ausente":              {"ALTER TABLE usuarios RENAME COLUMN senha_hash TO hash_incompativel"},
		"objeto com prefixo sqlite":   {"CREATE TABLE sqliteExtra (id INTEGER)"},
		"migração incompleta":         {"UPDATE schema_migrations SET dirty=1"},
		"versão falsa":                {"DROP TABLE schema_migrations", "CREATE TABLE schema_migrations (invalido TEXT)", "PRAGMA user_version=5"},
		"JSON inválido":               {`INSERT INTO execucoes (id,envio,status,dados,criada_em) VALUES ('r','e','concluida','{','2026')`},
		"tipo JSON incompatível":      {`INSERT INTO projetos (id,dados,criado_em,atualizado_em) VALUES ('p','{"id":"p","criado_em":7}','2026','2026')`},
		"identificador com travessia": {`INSERT INTO projetos (id,dados,criado_em,atualizado_em) VALUES ('../fora','{"id":"../fora"}','2026','2026')`},
		"relação inválida":            {"PRAGMA foreign_keys=OFF", `INSERT INTO sessoes (token_hash,usuario_id,criada_em,expira_em,ultimo_uso) VALUES ('x',999,'2026','2026','2026')`},
	}
	for name, queries := range cases {
		t.Run(name, func(t *testing.T) {
			data := dbBytes(t, queries)
			_, err := Stage(context.Background(), t.TempDir(), bytes.NewReader(bundle(t, manifest(), entry{name: "lab.db", kind: tar.TypeReg, body: string(data)})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("incompatible database accepted: %v", err)
			}
		})
	}
}

func TestStageChecksGzipFooterAndTrailingContent(t *testing.T) {
	good := bundle(t, manifest(), entry{name: "lab.db", kind: tar.TypeReg, body: string(dbBytes(t, nil))})
	badCRC := bytes.Clone(good)
	badCRC[len(badCRC)-8] ^= 1
	var extra bytes.Buffer
	gz := gzip.NewWriter(&extra)
	if _, err := gz.Write([]byte("conteúdo extra")); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"rodapé incompleto": good[:len(good)-4],
		"checksum inválido": badCRC,
		"outro conteúdo":    append(bytes.Clone(good), extra.Bytes()...),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Stage(context.Background(), t.TempDir(), bytes.NewReader(data)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("incomplete gzip accepted: %v", err)
			}
		})
	}
}

func exportedState(t *testing.T) []byte {
	t.Helper()
	root, db := sourceLab(t)
	var buf bytes.Buffer
	if err := Export(context.Background(), root, db.DB, &buf, ExportOptions{IncludeTests: true}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestConfirmedImportCannotBeReplacedOrCanceled(t *testing.T) {
	data := exportedState(t)
	root := targetLab(t)
	p, err := Stage(context.Background(), root, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	stageMu.Lock()
	if err := Confirm(root); !errors.Is(err, ErrBusy) {
		stageMu.Unlock()
		t.Fatalf("confirm did not serialize with upload: %v", err)
	}
	if err := CancelPending(root); !errors.Is(err, ErrBusy) {
		stageMu.Unlock()
		t.Fatalf("cancel did not serialize with upload: %v", err)
	}
	stageMu.Unlock()
	if err := Confirm(root); err != nil {
		t.Fatal(err)
	}
	if err := CancelPending(root); !errors.Is(err, ErrBusy) {
		t.Fatalf("confirmed import canceled: %v", err)
	}
	if _, err := Stage(context.Background(), root, bytes.NewReader(data)); !errors.Is(err, ErrBusy) {
		t.Fatalf("confirmed import replaced: %v", err)
	}
	pending, err := PendingImport(root)
	if err != nil || pending == nil || pending.Dir != p.Dir || !pending.Confirmed {
		t.Fatalf("confirmed import changed: %+v %v", pending, err)
	}
}

func TestRollbackAfterInitializationFailure(t *testing.T) {
	root := targetLab(t)
	if _, err := Stage(context.Background(), root, bytes.NewReader(exportedState(t))); err != nil {
		t.Fatal(err)
	}
	if err := Confirm(root); err != nil {
		t.Fatal(err)
	}
	outcome, err := ApplyPending(context.Background(), root)
	if err != nil || outcome == nil || !outcome.OK || !exists(journalFile(root)) {
		t.Fatalf("swap must retain recovery journal: %+v %v", outcome, err)
	}
	if err := os.WriteFile(filepath.Join(root, "lab.json"), []byte(`{"cpus_alvo":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, startupErr := lab.LoadLab(root)
	if startupErr == nil {
		t.Fatal("invalid local configuration unexpectedly initialized")
	}
	outcome, err = RollbackPending(root, startupErr)
	if err != nil || outcome == nil || outcome.OK {
		t.Fatalf("rollback: %+v %v", outcome, err)
	}
	assertOriginalState(t, root)
}

func TestRollbackResumesAfterUnrecordedRename(t *testing.T) {
	root := targetLab(t)
	p, err := Stage(context.Background(), root, bytes.NewReader(exportedState(t)))
	if err != nil {
		t.Fatal(err)
	}
	j, err := prepare(context.Background(), root, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := swap(root, j); err != nil {
		t.Fatal(err)
	}
	j.Rollback, j.Error = true, "falha de inicialização"
	if err := writeJSON(journalFile(root), j); err != nil {
		t.Fatal(err)
	}
	m := j.Moves[j.Completed-1]
	if err := performMove(root, move{m.To, m.From}); err != nil {
		t.Fatal(err)
	}
	outcome, err := ApplyPending(context.Background(), root)
	if err != nil || outcome == nil || outcome.OK {
		t.Fatalf("resume rollback: %+v %v", outcome, err)
	}
	assertOriginalState(t, root)
}

func assertOriginalState(t *testing.T, root string) {
	t.Helper()
	db := openLab(t, root)
	defer db.Close()
	if count(t, db, "SELECT count(*) FROM usuarios WHERE login='novo'") != 1 || count(t, db, "SELECT count(*) FROM usuarios WHERE login='ana'") != 0 {
		t.Fatal("original database not restored")
	}
	if data, err := os.ReadFile(filepath.Join(root, "dados", "projetos", "antigo", "HEAD")); err != nil || string(data) != "antigo" {
		t.Fatalf("original project not restored: %q %v", data, err)
	}
	pending, err := PendingImport(root)
	if err != nil || pending == nil || pending.Confirmed || exists(journalFile(root)) {
		t.Fatalf("rollback recovery metadata: %+v %v", pending, err)
	}
}

func TestStateReplacementExcludesOpenDatabases(t *testing.T) {
	root := targetLab(t)
	db := openLab(t, root)
	if unlock, err := database.LockState(root); err == nil {
		unlock()
		t.Fatal("replacement lock accepted while database open")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	unlock, err := database.LockState(root)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if db, err := database.Open(root); err == nil {
		db.Close()
		t.Fatal("database opened during replacement")
	}
}

func TestExportAndImportPreservePrivateModes(t *testing.T) {
	root, db := sourceLab(t)
	secret := filepath.Join(root, "dados", "artefatos", "notas.md")
	if err := os.Chmod(secret, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "dados", "relatos", "1"), 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := Export(context.Background(), root, db.DB, &buf, ExportOptions{IncludeTests: true}); err != nil {
		t.Fatal(err)
	}
	dst := targetLab(t)
	if _, err := Stage(context.Background(), dst, &buf); err != nil {
		t.Fatal(err)
	}
	if err := Confirm(dst); err != nil {
		t.Fatal(err)
	}
	outcome, err := ApplyPending(context.Background(), dst)
	if err != nil || outcome == nil || !outcome.OK {
		t.Fatalf("apply: %+v %v", outcome, err)
	}
	for name, mode := range map[string]os.FileMode{"lab.db": 0o600, "artefatos/notas.md": 0o600, "relatos/1": 0o700} {
		info, err := os.Stat(filepath.Join(dst, "dados", name))
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("private mode changed for %s: %v %v", name, info, err)
		}
	}
	checkApplied(t, dst, outcome, true)
}

func TestImportNeverSchedulesSourceQueue(t *testing.T) {
	root, db := sourceLab(t)
	exec(t, db, `INSERT INTO execucoes (id,envio,status,dados,criada_em) VALUES ('queued','e1','na_fila','{"id":"queued","status":"na_fila"}','`+now+`')`)
	exec(t, db, `INSERT INTO execucoes (id,envio,status,dados,criada_em) VALUES ('running','e1','executando','{"id":"running","status":"executando","iniciada_em":"2026-01-01T12:00:00Z","etapas":[{"nome":"Build","status":"ok","fim":"2026-01-01T12:01:00Z"},{"nome":"Rodada","status":"rodando","inicio":"2026-01-01T12:01:00Z"},{"nome":"Relatório","status":"pendente"}]}','`+now+`')`)
	var buf bytes.Buffer
	if err := Export(context.Background(), root, db.DB, &buf, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	dst := targetLab(t)
	if _, err := Stage(context.Background(), dst, &buf); err != nil {
		t.Fatal(err)
	}
	if err := Confirm(dst); err != nil {
		t.Fatal(err)
	}
	if o, err := ApplyPending(context.Background(), dst); err != nil || o == nil || !o.OK {
		t.Fatalf("apply: %+v %v", o, err)
	}
	imported := openLab(t, dst)
	defer imported.Close()
	var status, data string
	if err := imported.DB.QueryRow("SELECT status,dados FROM execucoes WHERE id='queued'").Scan(&status, &data); err != nil {
		t.Fatal(err)
	}
	if status != lab.StatusStopped || !strings.Contains(data, "teste não retomado após importar") {
		t.Fatalf("source queue was not interrupted: %s %s", status, data)
	}
	var ended, stepEnd, completedEnd string
	if err := imported.DB.QueryRow(`SELECT status,terminada_em,json_extract(dados,'$.etapas[1].fim'),json_extract(dados,'$.etapas[0].fim') FROM execucoes WHERE id='running' AND json_extract(dados,'$.etapas[1].status')='erro' AND json_extract(dados,'$.etapas[2].status')='pendente'`).Scan(&status, &ended, &stepEnd, &completedEnd); err != nil {
		t.Fatal("execução importada deixou etapa rodando:", err)
	}
	if status != lab.StatusStopped || ended == "" || stepEnd == "" || completedEnd != "2026-01-01T12:01:00Z" {
		t.Fatalf("encerramento importado: %s %s %s %s", status, ended, stepEnd, completedEnd)
	}
}

func TestStageSanitizesImportedModes(t *testing.T) {
	ctx := context.Background()
	root := targetLab(t)
	m := manifest()
	p, err := Stage(ctx, root, bytes.NewReader(bundle(t, m,
		entry{name: "lab.db", kind: tar.TypeReg, mode: 0o7777, body: string(dbBytes(t, []string{"ANALYZE"}))},
		entry{name: "artefatos/teste", kind: tar.TypeDir, mode: 0o7777},
		entry{name: "artefatos/teste/script", kind: tar.TypeReg, mode: 0o7777, body: "teste"},
		entry{name: "artefatos/teste/dados", kind: tar.TypeReg, mode: 0o022, body: "teste"},
	)))
	if err != nil {
		t.Fatal(err)
	}
	checkModes := func(dir string) {
		t.Helper()
		for name, want := range map[string]os.FileMode{
			"lab.db": 0o600, "artefatos/teste": 0o755, "artefatos/teste/script": 0o755, "artefatos/teste/dados": 0o600,
		} {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			const permissionBits = os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky
			if got := info.Mode() & permissionBits; got != want {
				t.Fatalf("%s: permissions %v, want %v", name, got, want)
			}
		}
	}
	checkModes(filepath.Join(importDir(root), p.Dir))
	if err := Confirm(root); err != nil {
		t.Fatal(err)
	}
	if o, err := ApplyPending(ctx, root); err != nil || o == nil || !o.OK {
		t.Fatalf("apply: %+v %v", o, err)
	}
	checkModes(filepath.Join(root, "dados"))
}

func TestImportDiscardsLegacyCloneAndReclonesFromStoredRemote(t *testing.T) {
	ctx := context.Background()
	remote := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := osexec.Command("git", append([]string{"-C", remote}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("-c", "user.name=Lab", "-c", "user.email=lab@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "primeiro")
	commit := git("rev-parse", "HEAD")
	src, db := sourceLab(t)
	project, err := json.Marshal(lab.Project{ID: "loja", Name: "Loja", Repo: remote, DefaultBranch: "main", Commit: commit})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(src, "dados", "lab.db"))
	if err != nil {
		t.Fatal(err)
	}
	root := targetLab(t)
	m := manifest()
	const config = "[core]\n\tbare = true\n"
	m.Sizes[partProjects] = int64(len(config))
	legacy := bundle(t, m,
		entry{name: "lab.db", kind: tar.TypeReg, body: string(data)},
		entry{name: "projetos/loja/repo/config", kind: tar.TypeReg, body: config},
	)
	if _, err := StageWithNetworkRepos(ctx, root, bytes.NewReader(legacy)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "repositório do projeto loja não permitido") {
		t.Fatalf("panel accepted a local Git remote: %v", err)
	}
	p, err := Stage(ctx, root, bytes.NewReader(legacy))
	if err != nil {
		t.Fatal(err)
	}
	if p.Manifest.Sizes[partProjects] != 0 || exists(filepath.Join(importDir(root), p.Dir, partProjects)) {
		t.Fatal("legacy clone was staged")
	}
	if err := Confirm(root); err != nil {
		t.Fatal(err)
	}
	if o, err := ApplyPending(ctx, root); err != nil || o == nil || !o.OK {
		t.Fatalf("apply: %+v %v", o, err)
	}
	dir := filepath.Join(root, "dados", partProjects, "loja")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("repo cache is not empty before first sync: %v %v", entries, err)
	}
	l, err := lab.LoadLab(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if ref, err := l.CheckRef(ctx, "loja", "main"); err != nil || ref.Commit != commit {
		t.Fatalf("could not clone from stored remote: %+v %v", ref, err)
	}
	if !exists(filepath.Join(dir, "repo", "config")) {
		t.Fatal("first sync did not create the clone")
	}
}

func TestExportDropsSessionsButPreservesGitHubConnection(t *testing.T) {
	ctx := context.Background()
	src, db := sourceLab(t)
	exec(t, db,
		`INSERT INTO sessoes (token_hash,usuario_id,criada_em,expira_em,ultimo_uso) SELECT 'session-hash',id,'2026','2026','2026' FROM usuarios WHERE login='ana'`,
		`INSERT INTO integracao_github (id,usuario_id,client_id,repositorio,login_github,token,expira_em,refresh_token,refresh_expira_em,atualizado_em) SELECT 1,id,'app','owner/repo','ana','access-token','2026','refresh-token','2026','2026' FROM usuarios WHERE login='ana'`,
	)
	var buf bytes.Buffer
	if err := Export(ctx, src, db.DB, &buf, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	if count(t, db, "SELECT count(*) FROM sessoes") != 1 {
		t.Fatal("export changed source sessions")
	}
	root := targetLab(t)
	p, err := Stage(ctx, root, &buf)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(importDir(root), p.Dir, "lab.db")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("session-hash")) {
		t.Fatal("exported database still contains the session hash")
	}
	staged := openLabFile(t, file)
	defer staged.Close()
	if count(t, &database.DB{DB: staged}, "SELECT count(*) FROM sessoes") != 0 {
		t.Fatal("export still has a session row")
	}
	var token, refresh string
	if err := staged.QueryRow("SELECT token,refresh_token FROM integracao_github WHERE id=1").Scan(&token, &refresh); err != nil || token != "access-token" || refresh != "refresh-token" {
		t.Fatalf("GitHub connection not transferred: %v", err)
	}
}
