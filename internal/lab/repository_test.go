package lab

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func testExecutable(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func testLab(t *testing.T) *Lab {
	t.Helper()
	l, err := LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.DB.Close() })
	l.validateScenario = func(string, string) error { return nil }
	return l
}

// From repository to test: clones, generates the commit upload (without .env), tests the first
// commit and each new one with the project's setup.
func TestSyncRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git indisponível")
	}
	l := testLab(t)
	origin := t.TempDir()
	files := map[string]string{
		"artisan":                               "#!/usr/bin/env php\n",
		"composer.json":                         `{"require": {"php": "^8.2", "laravel/framework": "^11.0"}}`,
		".env":                                  "APP_KEY=segredo-do-dev\n",
		".env.example":                          "DB_CONNECTION=pgsql\n",
		"lab-carga/fila.js":                     "export default function () {}\n",
		"lab-carga/montagem.json":               `{"cpu_app": "4", "niveis": [5, 10]}`,
		"database/seeders/LabCargaSeeder.php":   "<?php class LabCargaSeeder extends Seeder {}",
		"database/seeders/DatabaseSeeder.php":   "<?php class DatabaseSeeder extends Seeder {}",
		"storage/framework/views/compilada.php": "lixo",
	}
	for name, content := range files {
		os.MkdirAll(filepath.Join(origin, filepath.Dir(name)), 0o755)
		os.WriteFile(filepath.Join(origin, name), []byte(content), 0o644)
	}
	testGit(t, origin, "init", "-q", "-b", "main")
	testGit(t, origin, "add", "-A", "-f")
	testGit(t, origin, "commit", "-q", "-m", "primeira versão")

	p := &Project{Name: "Portal Inscrições", Repo: origin, DefaultBranch: "main", DB: "mysql", DetectDB: true, Requester: "equipe", RunOnUpdate: true}
	if err := l.NewProject(p); err != nil {
		t.Fatal(err)
	}
	if p.ID != "portal-inscricoes" || len(p.Secret) != 32 {
		t.Errorf("projeto: id %q segredo %q", p.ID, p.Secret)
	}
	// A test that cannot be created (lab frozen by an update) is retried on the next fetch.
	l.frozenFor = "atualização"
	if err := l.sync(context.Background(), p.ID, false); err == nil || len(l.queue) != 0 {
		t.Fatalf("teste automático criado com o laboratório congelado: %v, fila %v", err, l.queue)
	}
	if q, _ := l.LoadProject(p.ID); !strings.Contains(q.Error, "teste automático não criado") {
		t.Fatalf("erro do teste automático: %q", q.Error)
	}
	l.frozenFor = ""
	if err := l.sync(context.Background(), p.ID, false); err != nil {
		t.Fatal(err)
	}
	p, _ = l.LoadProject(p.ID)
	if p.Upload == "" || p.Message != "primeira versão" || p.Error != "" {
		t.Fatalf("depois do clone: %+v", p)
	}
	if p.DB != "pgsql" || p.DetectDB {
		t.Errorf("banco do .env.example: %q (detectar %v)", p.DB, p.DetectDB)
	}
	u, err := l.LoadUpload(p.Upload)
	if err != nil {
		t.Fatal(err)
	}
	codeDir := filepath.Join(l.UploadDir(u.ID), "codigo")
	if _, err := os.Stat(filepath.Join(codeDir, ".env")); err == nil {
		t.Error(".env do repositório não pode entrar no envio")
	}
	if _, err := os.Stat(filepath.Join(codeDir, "storage/framework/views/compilada.php")); err == nil {
		t.Error("views compiladas não podem entrar no envio")
	}
	if u.Commit != p.Commit || u.Hash != p.Commit[:12] || u.Repository != p.ID || len(u.Detection.Scenarios) != 1 || u.Detection.Setup == nil {
		t.Errorf("envio: %+v", u)
	}
	// The first commit of the default branch is tested too: pasting the link is enough.
	if len(l.queue) != 1 {
		t.Fatalf("primeiro commit sem teste automático: fila %v", l.queue)
	}
	if e, err := l.LoadRun(l.queue[0]); err != nil || e.Commit != p.Commit || !strings.HasPrefix(e.Requester, "automático") {
		t.Fatalf("primeiro teste automático: %+v, %v", e, err)
	}

	// Same commit: nothing changes.
	if err := l.sync(context.Background(), p.ID, false); err != nil {
		t.Fatal(err)
	}
	if q, _ := l.LoadProject(p.ID); q.Upload != p.Upload {
		t.Errorf("mesmo commit gerou outro envio: %s → %s", p.Upload, q.Upload)
	}

	// New commit: new upload and automatic test with the repository's setup.
	os.WriteFile(filepath.Join(origin, "lab-carga", "login.js"), []byte("export default function () {}\n"), 0o644)
	testGit(t, origin, "add", "-A")
	testGit(t, origin, "commit", "-q", "-m", "cenário de login")
	if err := l.sync(context.Background(), p.ID, false); err != nil {
		t.Fatal(err)
	}
	q, _ := l.LoadProject(p.ID)
	if q.Commit == p.Commit || q.Upload == p.Upload || q.Message != "cenário de login" {
		t.Fatalf("commit novo não chegou: %+v", q)
	}
	if len(l.queue) != 2 {
		t.Fatalf("teste automático não enfileirado: fila %v", l.queue)
	}
	e, err := l.LoadRun(l.queue[1])
	if err != nil {
		t.Fatal(err)
	}
	if e.Commit != q.Commit || e.Params.AppCPU != "4" || len(e.Params.Scenarios) != 2 || e.Params.DB != "pgsql" || !strings.HasPrefix(e.Requester, "automático") {
		t.Errorf("execução automática: %+v", e)
	}
}

func TestAdjustToUpload(t *testing.T) {
	u := testUpload()
	u.Detection.Scenarios = []string{"login"}
	par := DefaultParams(u)
	par.Scenarios, par.Seeder, par.Environment, par.ComposeEntry = []string{"fila", "login"}, "Sumiu", EnvCompose, "web"
	par = AdjustToUpload(par, u)
	if strings.Join(par.Scenarios, ",") != "login" || par.Seeder != "LabCargaSeeder" || par.Environment != EnvDefault {
		t.Errorf("ajustado: %+v", par)
	}
}

func TestValidateProject(t *testing.T) {
	base := Project{Name: "x", Repo: "git@gitlab.local:equipe/x.git", DefaultBranch: "main", DB: "mysql"}
	if err := ValidateProject(&base); err != nil {
		t.Errorf("válido recusado: %v", err)
	}
	for _, repo := range []string{"--upload-pack=touch /tmp/x", "ext::sh -c touch% /tmp/x", "", "relativo/caminho"} {
		p := base
		p.Repo = repo
		if ValidateProject(&p) == nil {
			t.Errorf("repositório %q aceito", repo)
		}
	}
	for _, b := range []string{"-x", "a..b", "com espaço"} {
		p := base
		p.DefaultBranch = b
		if ValidateProject(&p) == nil {
			t.Errorf("branch %q aceita", b)
		}
	}
}

func TestLegacyProject(t *testing.T) {
	var p Project
	if err := json.Unmarshal([]byte(`{"branch":"principal"}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.DefaultBranch != "principal" || len(p.TrackBranches) != 1 || p.TrackBranches[0] != "principal" {
		t.Fatalf("projeto legado: %+v", p)
	}
	b, err := json.Marshal(p)
	if err != nil || strings.Contains(string(b), `"branch":`) {
		t.Fatalf("projeto serializado: %s, %v", b, err)
	}
}

func TestDetectConvention(t *testing.T) {
	v := &RefCheck{}
	detectConvention("lab-carga/fila.js\nlab-carga/lab.js\nlab-carga/outros/interno.js\nlab-carga/montagem.json\ndatabase/seeders/LabCargaSeeder.php", v)
	if strings.Join(v.Scenarios, ",") != "fila" || !v.Setup || !v.Seeder || !v.Ready {
		t.Fatalf("detecção: %+v", v)
	}
	v = &RefCheck{}
	detectConvention("lab-carga/montagem.json", v)
	if v.Ready || len(v.Scenarios) != 0 {
		t.Fatalf("sem cenários: %+v", v)
	}
}

func TestLocalRepositoryBranches(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git indisponível")
	}
	l := testLab(t)
	origin := t.TempDir()
	testGit(t, origin, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(origin, "artisan"), []byte("#!/usr/bin/env php\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(origin, "lab-carga"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origin, "lab-carga", "carga.js"), []byte("export default function () {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, origin, "add", ".")
	testGit(t, origin, "commit", "-q", "-m", "principal")
	testGit(t, origin, "branch", "mesmo-commit")
	testGit(t, origin, "checkout", "-q", "-b", "sem-testes")
	testGit(t, origin, "rm", "-q", "lab-carga/carga.js")
	testGit(t, origin, "commit", "-q", "-m", "sem cenários")
	p := &Project{Name: "app", Repo: "file://" + origin, DefaultBranch: "main", TrackBranches: []string{"main", "sem-testes"}, DB: "pgsql", Requester: "equipe"}
	if err := l.NewProject(p); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	branches, err := l.ListBranches(ctx, p.ID)
	if err != nil || len(branches) != 3 {
		t.Fatalf("branches: %+v, %v", branches, err)
	}
	// An old single-branch clone is migrated without losing the other branch.
	testGit(t, l.projectDir(p.ID), "clone", "-q", "--single-branch", "--branch", "main", p.Repo, "repo")
	v, err := l.CheckRef(ctx, p.ID, "sem-testes")
	if err != nil || v.Ready || len(v.Scenarios) != 0 {
		t.Fatalf("verificação: %+v, %v", v, err)
	}
	v, err = l.CheckRef(ctx, p.ID, "main")
	if err != nil || !v.Ready || strings.Join(v.Scenarios, ",") != "carga" {
		t.Fatalf("verificação: %+v, %v", v, err)
	}
	first, err := l.CreateRefUpload(ctx, p.ID, "main", "alice")
	if err != nil {
		t.Fatal(err)
	}
	second, err := l.CreateRefUpload(ctx, p.ID, "mesmo-commit", "bob")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID || second.Branch != "mesmo-commit" || second.Requester != "alice" {
		t.Fatalf("reuso: %+v / %+v", first, second)
	}
	saved, err := l.LoadUpload(first.ID)
	if err != nil || saved.Branch != "main" || saved.Requester != "alice" {
		t.Fatalf("envio salvo: %+v, %v", saved, err)
	}
	branches, err = l.ListBranches(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range branches {
		if b.Ready != (b.Name != "sem-testes") || !b.Checked {
			t.Errorf("estado de %s: %+v", b.Name, b)
		}
	}
	if err := l.sync(ctx, p.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(l.queue) != 0 {
		t.Fatalf("primeira sincronização não deve enfileirar: %v", l.queue)
	}
}

func TestRepoKey(t *testing.T) {
	same := []string{
		"https://github.com/equipe/app",
		"https://github.com/equipe/app.git",
		"https://GitHub.com/equipe/app/",
		"http://usuario:token@github.com/equipe/app.git",
		"git@github.com:equipe/app.git",
		"git@github.com:equipe/app",
		"ssh://git@github.com/equipe/app.git",
		"ssh://git@github.com:22/equipe/app.git",
	}
	for _, repo := range same {
		if got := RepoKey(repo); got != "github.com/equipe/app" {
			t.Errorf("RepoKey(%q) = %q", repo, got)
		}
		if got := RepoName(repo); got != "app" {
			t.Errorf("RepoName(%q) = %q", repo, got)
		}
	}
	if RepoKey("/srv/git/app.git") != RepoKey("file:///srv/git/app") {
		t.Error("caminho local e file:// deveriam coincidir")
	}
	for _, other := range []string{"https://github.com/equipe/app2", "https://gitlab.com/equipe/app", "git@github.com:outra/app.git", "/srv/git/equipe/app"} {
		if RepoKey(other) == "github.com/equipe/app" {
			t.Errorf("%q confundido com github.com/equipe/app", other)
		}
	}
}

func TestProjectUniqueRepoAndMembers(t *testing.T) {
	l := testLab(t)
	p := &Project{Name: "app", Repo: "https://github.com/equipe/app", DefaultBranch: "main", DB: "mysql", OwnerID: 7}
	if err := l.NewProject(p); err != nil {
		t.Fatal(err)
	}
	if !p.IsMember(7) || p.Shared() {
		t.Fatalf("dono fora dos membros: %+v", p)
	}
	var dup *DuplicateRepoError
	err := l.NewProject(&Project{Name: "outro", Repo: "git@github.com:equipe/app.git", DefaultBranch: "main", DB: "mysql"})
	if !errors.As(err, &dup) || dup.ID != p.ID {
		t.Fatalf("repositório repetido: %v", err)
	}
	q := &Project{Name: "segundo", Repo: "https://github.com/equipe/outro", DefaultBranch: "main", DB: "mysql"}
	if err := l.NewProject(q); err != nil {
		t.Fatal(err)
	}
	_, err = l.UpdateProject(q.ID, func(cur *Project) error {
		cur.Repo = "ssh://git@github.com/equipe/app.git"
		return nil
	})
	if !errors.As(err, &dup) || dup.ID != p.ID {
		t.Fatalf("edição para repositório repetido: %v", err)
	}
	if _, err := l.AddMember(p.ID, 8); err != nil {
		t.Fatal(err)
	}
	if _, err := l.AddMember(p.ID, 8); err != nil {
		t.Fatal(err)
	}
	if cur, _ := l.LoadProject(p.ID); len(cur.Members) != 2 {
		t.Fatalf("membros: %v", cur.Members)
	}
	if _, err := l.RemoveMember(p.ID, 7); !errors.Is(err, ErrOwnerMember) {
		t.Fatalf("dono removido: %v", err)
	}
	if cur, err := l.RemoveMember(p.ID, 8); err != nil || cur.IsMember(8) {
		t.Fatalf("saída do membro: %+v, %v", cur, err)
	}
}

func TestRemoteDefaultBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git indisponível")
	}
	origin := t.TempDir()
	testGit(t, origin, "init", "-q", "-b", "principal")
	os.WriteFile(filepath.Join(origin, "artisan"), nil, 0o644)
	testGit(t, origin, "add", ".")
	testGit(t, origin, "commit", "-q", "-m", "x")
	if b, err := RemoteDefaultBranch(context.Background(), origin); err != nil || b != "principal" {
		t.Fatalf("branch padrão: %q, %v", b, err)
	}
	if _, err := RemoteDefaultBranch(context.Background(), filepath.Join(origin, "nao-existe")); err == nil {
		t.Fatal("repositório inexistente aceito")
	}
}

func TestRepoFromLink(t *testing.T) {
	cases := map[string]string{
		"https://gitlab.exemplo.org/equipe/app":                            "https://gitlab.exemplo.org/equipe/app",
		"https://gitlab.local/grupo/sub/app/-/tree/develop?ref_type=heads": "https://gitlab.local/grupo/sub/app",
		"https://gitlab.local/grupo/app/-/blob/main/routes/web.php#L10":    "https://gitlab.local/grupo/app",
		"https://github.com/equipe/app/tree/feature/x":                     "https://github.com/equipe/app",
		" https://github.com/equipe/app.git ":                              "https://github.com/equipe/app.git",
		"git@gitlab.local:grupo/app.git":                                   "git@gitlab.local:grupo/app.git",
		"https://gitlab.local/grupo/a%2Fb%2D/-/tree/main":                  "https://gitlab.local/grupo/a%2Fb%2D",
	}
	for in, want := range cases {
		if got := RepoFromLink(in); got != want {
			t.Errorf("RepoFromLink(%q) = %q, quer %q", in, got, want)
		}
	}
	if got := sshAddress("https://[2001:db8::1]/grupo/app"); got != "" {
		t.Errorf("IPv6 sem endereço SSH equivalente: %q", got)
	}
}

// A private repository pasted as an HTTPS link is reached through its SSH address, which is kept.
func TestResolveRepoFallsBackToSSH(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git indisponível")
	}
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	host, _, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	origin := t.TempDir()
	testGit(t, origin, "init", "-q", "-b", "principal")
	testGit(t, origin, "commit", "-q", "--allow-empty", "-m", "x")
	t.Setenv("TEST_SSH_ORIGIN", origin)
	t.Setenv("GIT_SSH_VARIANT", "ssh")
	testExecutable(t, "ssh", `for arg; do :; done
case "$arg" in
    "git-upload-pack 'grupo/app.git'") exec git upload-pack "$TEST_SSH_ORIGIN" ;;
    *) exit 1 ;;
esac`)
	wantRepo := "git@" + host + ":grupo/app.git"
	repo, branch, err := ResolveNetworkRepo(context.Background(), server.URL+"/grupo/app")
	if err != nil || repo != wantRepo || branch != "principal" {
		t.Fatalf("ResolveNetworkRepo = %q, %q, %v", repo, branch, err)
	}
	if _, _, err := ResolveNetworkRepo(context.Background(), server.URL+"/grupo/outro"); err == nil || !strings.Contains(err.Error(), "por SSH") {
		t.Fatalf("sem acesso por nenhum dos dois: %v", err)
	}
}

func TestNetworkRepositoryValidation(t *testing.T) {
	for _, tc := range []struct {
		repo string
		want error
	}{
		{"https://github.com/equipe/app", nil},
		{"https://GITLAB.COM:443/equipe/app", nil},
		{"git@bitbucket.org:equipe/app.git", nil},
		{"git@gitlab.exemplo.org:equipe/app.git", nil},
		{"git://github.com/equipe/app.git", nil},
		{"ssh://git@gitlab.local:2222/equipe/app.git", nil},
		{"https://oauth2:token@gitlab.local/equipe/app.git", nil},
		{"ssh://git:senha@github.com/equipe/app", errInvalidRepo},
		{"https://github.com/equipe/app?token=x", errInvalidRepo},
		{"https://github.com/equipe/app#x", errInvalidRepo},
		{"https://github.com", errInvalidRepo},
		{"https://github.com:65536/equipe/app", errInvalidRepo},
		{"/srv/repos/app", errLocalRepo},
		{"file:///srv/repos/app", errLocalRepo},
	} {
		if err := ValidateNetworkRepo(tc.repo); !errors.Is(err, tc.want) {
			t.Errorf("ValidateNetworkRepo(%q) = %v, want %v", tc.repo, err, tc.want)
		}
	}
	for _, repo := range []string{"/srv/repos/app", "file:///srv/repos/app"} {
		if err := ValidateRepo(repo); err != nil {
			t.Errorf("ValidateRepo(%q) = %v", repo, err)
		}
	}
	got, err := NormalizeNetworkRepo(" https://gitlab.local/equipe/app/-/tree/main?ref_type=heads#L10 ")
	if err != nil || got != "https://gitlab.local/equipe/app" {
		t.Fatalf("NormalizeNetworkRepo = %q, %v", got, err)
	}
}

func TestProjectRepositoryValidationOnSave(t *testing.T) {
	l := testLab(t)
	project := &Project{Name: "app", Repo: "https://github.com/equipe/app", DefaultBranch: "main", DB: "mysql"}
	if err := l.NewProject(project); err != nil {
		t.Fatal(err)
	}
	if _, err := l.UpdateProject(project.ID, func(p *Project) error {
		p.Repo = "https://github.com/equipe/app?token=x"
		return nil
	}); !errors.Is(err, errInvalidRepo) {
		t.Fatalf("UpdateProject aceitou endereço inválido: %v", err)
	}
	saved, err := l.LoadProject(project.ID)
	if err != nil || saved.Repo != project.Repo {
		t.Fatalf("repositório mudou: %+v, %v", saved, err)
	}
}

// Local commands get no Git transport; remote ones keep Git's defaults.
func TestGitTransportOnlyForRemoteCommands(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "herdado")
	testExecutable(t, "git", `printf '%s' "${GIT_ALLOW_PROTOCOL-unset}"`)
	ctx := context.Background()
	if got, err := gitRemote(ctx, "", "https://gitlab.local/org/app", "ls-remote"); err != nil || got != "herdado" {
		t.Errorf("comando remoto: %q, %v", got, err)
	}
	if got, err := git(ctx, "", "rev-parse", "HEAD"); err != nil || got != "" {
		t.Errorf("protocolos de comandos locais: %q, %v", got, err)
	}
}

// Git diagnostics stay visible (e.g. "Permission denied (publickey)"), without
// the token of an HTTPS address.
func TestGitErrorsHideCredentials(t *testing.T) {
	const diagnostic = `fatal: unable to access 'https://oauth2:token-reservado@gitlab.local/org/app/': The requested URL returned error: 403`
	testExecutable(t, "git", "cat >&2 <<'EOF'\n"+diagnostic+"\nEOF\nexit 1")
	_, err := RemoteDefaultBranch(context.Background(), "https://oauth2:token-reservado@gitlab.local/org/app")
	if err == nil || strings.Contains(err.Error(), "reservado") || !strings.Contains(err.Error(), "https://***@gitlab.local/org/app/") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("diagnóstico: %v", err)
	}
	for in, want := range map[string]string{
		"https://usuario:token-reservado@github.com/org/app?access_token=outro": "https://github.com/org/app",
		"ssh://git@github.com/org/app":                                          "ssh://git@github.com/org/app",
		"https://usuario:%ZZ@github.com/org/app":                                "[endereço omitido]",
	} {
		if got := SanitizeRepo(in); got != want {
			t.Errorf("SanitizeRepo(%q) = %q, esperava %q", in, got, want)
		}
	}
}

func TestArchiveStopsAfterExtractionError(t *testing.T) {
	l := testLab(t)
	project := &Project{ID: "archive-test"}
	if err := os.MkdirAll(filepath.Join(l.projectDir(project.ID), "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	testExecutable(t, "git", "printf '%0512d' 1\nexec yes")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := l.uploadFromCommit(ctx, project, "main", "", "0123456789abcdef", "")
	if !errors.Is(err, tar.ErrHeader) || ctx.Err() != nil {
		t.Fatalf("erro de extração: %v; prazo: %v", err, ctx.Err())
	}
}

func TestFindCommitUploadIgnoresPreviousProject(t *testing.T) {
	l := testLab(t)
	created := time.Now()
	project := &Project{ID: "reused", CreatedAt: created}
	upload := &Upload{ID: "old-upload", Repository: project.ID, Commit: "abc", CreatedAt: created.Add(-time.Hour)}
	if err := l.SaveUpload(upload); err != nil {
		t.Fatal(err)
	}
	if got, err := l.findCommitUpload(project, upload.Commit); err != nil || got != nil {
		t.Fatalf("envio anterior ao projeto reutilizado: %+v, %v", got, err)
	}
	upload.ID, upload.CreatedAt = "current-upload", created
	if err := l.SaveUpload(upload); err != nil {
		t.Fatal(err)
	}
	if got, err := l.findCommitUpload(project, upload.Commit); err != nil || got == nil || got.ID != upload.ID {
		t.Fatalf("envio do projeto atual não encontrado: %+v, %v", got, err)
	}
}

// The default branch comes first, then main/master and homolog, then the most recent commits;
// branches whose date is unknown (commit not fetched yet) go last, by name.
func TestSortBranches(t *testing.T) {
	list := []RepoBranch{
		{Name: "antiga", Date: "2026-01-01T10:00:00-03:00"},
		{Name: "sem-data-b"},
		{Name: "homolog", Date: "2025-01-01T10:00:00-03:00"},
		{Name: "recente", Date: "2026-11-12T10:00:00-03:00"},
		{Name: "main", Date: "2025-06-01T10:00:00-03:00"},
		{Name: "sem-data-a"},
		{Name: "develop", Date: "2026-11-13T09:00:00-03:00"},
	}
	sortBranches(list, "develop")
	var got []string
	for _, b := range list {
		got = append(got, b.Name)
	}
	if want := "develop main homolog recente antiga sem-data-a sem-data-b"; strings.Join(got, " ") != want {
		t.Fatalf("ordem %v, quer %s", got, want)
	}
}
