package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type tarEntry struct {
	name     string
	body     string
	typeflag byte
	link     string
}

func makeTarGz(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		flag := e.typeflag
		if flag == 0 {
			flag = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Typeflag: flag, Mode: 0o755, Linkname: e.link}
		if flag == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if flag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// fakeGitHub serves the canonical API, web and CDN origins through a local transport.
type fakeGitHub struct {
	api, cdn *httptest.Server
	mu       sync.Mutex
	assets   map[int64][]byte
	releases []githubRelease
	cdnAuth  []string
	listed   int
	redirect string
}

func newFakeGitHub(t *testing.T, token string) *fakeGitHub {
	f := &fakeGitHub{assets: map[int64][]byte{}}
	redirect := func(w http.ResponseWriter, r *http.Request, id int64) {
		target := f.redirect
		if target == "" {
			target = fmt.Sprintf("https://release-assets.githubusercontent.com/github-production-release-asset/%d", id)
		}
		http.Redirect(w, r, target, http.StatusFound)
	}
	f.cdn = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "" || r.Header.Get("X-GitHub-Api-Version") != "" {
			t.Error("upstream headers forwarded to release storage")
		}
		f.mu.Lock()
		f.cdnAuth = append(f.cdnAuth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		var id int64
		fmt.Sscanf(r.URL.Path, "/github-production-release-asset/%d", &id)
		w.Write(f.assets[id])
	}))
	f.api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantAuth := ""
		if strings.HasPrefix(r.URL.Path, "/repos/") && token != "" {
			wantAuth = "Bearer " + token
		}
		if r.Header.Get("Authorization") != wantAuth {
			http.Error(w, "token incorreto", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/repos/bcosta19/lab-carga/releases":
			f.mu.Lock()
			f.listed++
			f.mu.Unlock()
			json.NewEncoder(w).Encode(f.releases)
		case strings.HasPrefix(r.URL.Path, "/repos/bcosta19/lab-carga/releases/assets/"):
			var id int64
			_, err := fmt.Sscanf(r.URL.Path, "/repos/bcosta19/lab-carga/releases/assets/%d", &id)
			if token == "" || r.Header.Get("Accept") != "application/octet-stream" || err != nil || f.assets[id] == nil {
				http.Error(w, "asset API request inválido", http.StatusBadRequest)
				return
			}
			redirect(w, r, id)
		case strings.HasPrefix(r.URL.Path, "/bcosta19/lab-carga/releases/download/"):
			if token != "" {
				http.NotFound(w, r)
				return
			}
			if r.Header.Get("Accept") != "application/octet-stream" {
				http.Error(w, "accept", http.StatusBadRequest)
				return
			}
			name := strings.TrimPrefix(r.URL.Path, "/bcosta19/lab-carga/releases/download/")
			for _, release := range f.releases {
				for _, asset := range release.Assets {
					if name == release.TagName+"/"+asset.Name {
						redirect(w, r, asset.ID)
						return
					}
				}
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() { f.api.Close(); f.cdn.Close() })
	return f
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func localTransport(t *testing.T, origins map[string]*httptest.Server) http.RoundTripper {
	t.Helper()
	return transportFunc(func(r *http.Request) (*http.Response, error) {
		server := origins[r.URL.Host]
		if r.URL.Scheme != "https" || server == nil {
			t.Errorf("unexpected upstream origin: %s", r.URL.Redacted())
			return nil, errors.New("unexpected upstream origin")
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = "http", strings.TrimPrefix(server.URL, "http://")
		return http.DefaultTransport.RoundTrip(r)
	})
}

// publish adds a release with the archive for amd64 and a checksums.txt.
func (f *fakeGitHub) publish(tag string, archive []byte, checksum string) {
	id := int64(len(f.assets) + 1)
	name := fmt.Sprintf("lab-carga-%s-linux-amd64.tar.gz", tag)
	f.assets[id], f.assets[id+1] = archive, []byte(checksum+"  "+name+"\n")
	f.releases = append(f.releases, githubRelease{
		TagName: tag, Name: tag, Body: "notas de " + tag, PublishedAt: "2026-11-12T10:00:00Z",
		Assets: []Asset{{ID: id, Name: name, Size: int64(len(archive))}, {ID: id + 1, Name: "checksums.txt", Size: int64(len(f.assets[id+1]))}},
	})
}

type fakeQueue struct {
	mu       sync.Mutex
	running  bool
	queued   int
	drains   int
	freezes  []bool
	released int
}

func (q *fakeQueue) Running() (bool, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.running, q.queued
}

func (q *fakeQueue) StartDrain() func() {
	q.mu.Lock()
	q.drains++
	q.mu.Unlock()
	return func() { q.mu.Lock(); q.drains--; q.mu.Unlock() }
}

func (q *fakeQueue) FreezeForUpdate(allowQueued bool) (func(), error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running || (!allowQueued && q.queued > 0) {
		return nil, errors.New("há teste em andamento")
	}
	q.freezes = append(q.freezes, allowQueued)
	return func() { q.mu.Lock(); q.released++; q.mu.Unlock() }, nil
}

func (q *fakeQueue) set(running bool, queued int) {
	q.mu.Lock()
	q.running, q.queued = running, queued
	q.mu.Unlock()
}

type fakeNotifier struct {
	mu    sync.Mutex
	items []string
}

func (n *fakeNotifier) SendToRole(role, kind, title, link string) {
	n.mu.Lock()
	n.items = append(n.items, role+"|"+kind+"|"+title+"|"+link)
	n.mu.Unlock()
}

func (n *fakeNotifier) list() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.items...)
}

type env struct {
	svc       *Service
	gh        *fakeGitHub
	queue     *fakeQueue
	notifier  *fakeNotifier
	exe       string
	restarted chan struct{}
	backups   []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWithToken(t, "")
}

func newEnvWithToken(t *testing.T, token string) *env {
	t.Helper()
	t.Setenv("LAB_UPDATE_GITHUB_TOKEN", token)
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bin, "lab-carga")
	if err := os.WriteFile(exe, []byte("binario-velho"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &env{gh: newFakeGitHub(t, token), queue: &fakeQueue{}, notifier: &fakeNotifier{}, exe: exe, restarted: make(chan struct{}, 4)}
	s := New(root, exe)
	s.current = "0.1.0"
	s.arch = "amd64"
	s.inContainer = func() bool { return false }
	s.verify = func(_ context.Context, binary, want string) error {
		b, err := os.ReadFile(binary)
		if err != nil || !strings.HasSuffix(string(b), "versao="+want) {
			return fmt.Errorf("versão inesperada em %s", binary)
		}
		return nil
	}
	s.upstream.Transport = localTransport(t, map[string]*httptest.Server{
		"api.github.com": e.gh.api, "github.com": e.gh.api, "release-assets.githubusercontent.com": e.gh.cdn,
	})
	s.Queue, s.Notify = e.queue, e.notifier
	s.Backup = func(_ context.Context, name string) (string, error) {
		e.backups = append(e.backups, name)
		return filepath.Join(root, "dados", "backups", "lab-"+name+".db"), nil
	}
	s.Schema = func(context.Context) (int, error) { return 7, nil }
	s.Restart = func() { e.restarted <- struct{}{} }
	s.pollEvery, s.restartDelay = 5*time.Millisecond, 0
	e.svc = s
	return e
}

// release publishes v1.2.3 whose binary is a text file ending with its version.
func (e *env) release(t *testing.T) []byte {
	t.Helper()
	archive := makeTarGz(t, tarEntry{name: "lab-carga", body: "binario-novo versao=1.2.3"}, tarEntry{name: "lab-carga.service", body: "[Unit]"})
	e.gh.publish("v1.2.3", archive, sha(archive))
	return archive
}

func (e *env) prepare(t *testing.T) {
	t.Helper()
	e.release(t)
	if err := e.svc.Prepare(context.Background(), "v1.2.3"); err != nil {
		t.Fatal(err)
	}
}

func statusOf(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

func TestLatestPicksNewestPublishedAndCaches(t *testing.T) {
	e := newEnv(t)
	archive := makeTarGz(t, tarEntry{name: "lab-carga", body: "x"})
	e.gh.publish("v1.0.0", archive, sha(archive))
	e.gh.publish("v1.5.0", archive, sha(archive))
	e.gh.publish("v2.0.0", archive, sha(archive))
	e.gh.publish("v1.10.0", archive, sha(archive))
	e.gh.releases[2].Draft = true
	e.gh.releases[3].Prerelease = true
	e.gh.releases = append(e.gh.releases, githubRelease{TagName: "nightly"})
	r, err := e.svc.Latest(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Tag != "v1.5.0" || !r.HasBinary || r.Binary.Name != "lab-carga-v1.5.0-linux-amd64.tar.gz" || r.Checksums.Name != "checksums.txt" || r.Body != "notas de v1.5.0" {
		t.Fatalf("release: %+v", r)
	}
	if _, err := e.svc.Latest(context.Background(), false); err != nil || e.gh.listed != 1 {
		t.Fatalf("cache: listed %d, err %v", e.gh.listed, err)
	}
	if _, err := e.svc.Latest(context.Background(), true); err != nil || e.gh.listed != 2 {
		t.Fatalf("forced: listed %d, err %v", e.gh.listed, err)
	}
	e.svc.arch = "arm64"
	if r, _ := e.svc.Latest(context.Background(), true); r.HasBinary {
		t.Fatal("arm64 asset does not exist")
	}
}

func TestLatestRejectsUpstreamFailure(t *testing.T) {
	e := newEnv(t)
	e.svc.upstream.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})
	st := e.svc.Status(context.Background(), false)
	if st.Latest != nil || !strings.Contains(st.QueryError, "GitHub") {
		t.Fatalf("status: %+v", st)
	}
	e.svc.check(context.Background())
	if len(e.notifier.list()) != 0 {
		t.Fatal("an upstream failure must not announce a release")
	}
}

func TestPrepareUsesCanonicalAnonymousUpstream(t *testing.T) {
	t.Setenv("LAB_GITHUB_REPO", "other/repo")
	t.Setenv("LAB_GITHUB_TOKEN", "feedback-only")
	e := newEnv(t)
	e.prepare(t)
	if len(e.gh.cdnAuth) != 2 {
		t.Fatalf("cdn requests: %v", e.gh.cdnAuth)
	}
	for _, a := range e.gh.cdnAuth {
		if a != "" {
			t.Fatalf("Authorization forwarded to the redirect host: %q", a)
		}
	}
	bin := filepath.Join(e.svc.tagDir("v1.2.3"), "lab-carga")
	if b, _ := os.ReadFile(bin); string(b) != "binario-novo versao=1.2.3" {
		t.Fatalf("binary = %q", b)
	}
	if info, _ := os.Stat(bin); info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(e.svc.tagDir("v1.2.3"), "lab-carga.service")); err == nil {
		t.Fatal("only the binary may be extracted")
	}
	if b, _ := os.ReadFile(e.exe); string(b) != "binario-velho" {
		t.Fatal("running binary touched")
	}
	if st := e.svc.Status(context.Background(), false); !st.Prepared || !st.Available {
		t.Fatalf("status: %+v", st)
	}
}

func TestPrepareChecksum(t *testing.T) {
	e := newEnv(t)
	archive := makeTarGz(t, tarEntry{name: "lab-carga", body: "x versao=1.2.3"})
	e.gh.publish("v1.2.3", archive, strings.Repeat("0", 64))
	err := e.svc.Prepare(context.Background(), "v1.2.3")
	if statusOf(err) != 422 || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("mismatch: %v", err)
	}
	if _, statErr := os.Stat(e.svc.tagDir("v1.2.3")); statErr == nil {
		t.Fatal("failed preparation must leave nothing behind")
	}

	// The archive must be listed in checksums.txt.
	e.gh.releases = nil
	e.gh.publish("v1.2.3", archive, sha(archive))
	e.gh.assets[e.gh.releases[0].Assets[1].ID] = []byte(sha(archive) + "  outro-arquivo.tar.gz\n")
	e.svc.cached = nil
	e.gh.releases[0].Assets[1].Size = int64(len(e.gh.assets[e.gh.releases[0].Assets[1].ID]))
	if err := e.svc.Prepare(context.Background(), "v1.2.3"); statusOf(err) != 422 || !strings.Contains(err.Error(), "não lista") {
		t.Fatalf("unlisted: %v", err)
	}
}

func TestExtractRefusesUnsafeArchives(t *testing.T) {
	dir := t.TempDir()
	cases := map[string][]tarEntry{
		"travessia":          {{name: "../lab-carga", body: "x"}},
		"travessia depois":   {{name: "lab-carga", body: "x"}, {name: "a/../../etc/passwd", body: "x"}},
		"absoluto":           {{name: "/usr/bin/lab-carga", body: "x"}},
		"symlink":            {{name: "lab-carga", typeflag: tar.TypeSymlink, link: "/bin/sh"}},
		"duplicado":          {{name: "lab-carga", body: "a"}, {name: "./lab-carga", body: "b"}},
		"sem binário":        {{name: "lab-carga.service", body: "x"}},
		"binário vazio":      {{name: "lab-carga", body: ""}},
		"binário em pasta":   {{name: "bin/lab-carga", body: "x"}},
		"binário como pasta": {{name: "lab-carga", typeflag: tar.TypeDir}},
	}
	for name, entries := range cases {
		archive := filepath.Join(dir, "a.tar.gz")
		dest := filepath.Join(dir, "lab-carga")
		os.Remove(dest)
		if err := os.WriteFile(archive, makeTarGz(t, entries...), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := extractBinary(archive, dest); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	defer func(old int64) { maxBinary = old }(maxBinary)
	maxBinary = 16
	archive := filepath.Join(dir, "big.tar.gz")
	os.WriteFile(archive, makeTarGz(t, tarEntry{name: "lab-carga", body: strings.Repeat("x", 17)}), 0o600)
	os.Remove(filepath.Join(dir, "lab-carga"))
	if _, _, err := extractBinary(archive, filepath.Join(dir, "lab-carga")); err == nil || !strings.Contains(err.Error(), "tamanho") {
		t.Fatalf("oversize: %v", err)
	}
	if err := os.WriteFile(archive, []byte("não é gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := extractBinary(archive, filepath.Join(dir, "lab-carga")); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestVersionCheckOnlyRunsWhenApplying(t *testing.T) {
	e := newEnv(t)
	archive := makeTarGz(t, tarEntry{name: "lab-carga", body: "binario versao=9.9.9"})
	e.gh.publish("v1.2.3", archive, sha(archive))
	ctx := context.Background()
	if err := e.svc.Prepare(ctx, "v1.2.3"); err != nil {
		t.Fatalf("preparing executed the binary: %v", err)
	}
	if err := e.svc.Apply(ctx, "v1.2.3", ApplyNow, "ana"); statusOf(err) != http.StatusUnprocessableEntity {
		t.Fatalf("version mismatch on apply: %v", err)
	}
	if len(e.backups) != 0 {
		t.Fatal("a mismatching version must not reach backup or installation")
	}
}

func TestRunVersion(t *testing.T) {
	script := filepath.Join(t.TempDir(), "lab-carga")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'versão: 1.2.3\\ncommit: abc\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runVersion(context.Background(), script, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if err := runVersion(context.Background(), script, "2.0.0"); err == nil || !strings.Contains(err.Error(), "1.2.3") {
		t.Fatalf("mismatch: %v", err)
	}
	if err := runVersion(context.Background(), filepath.Join(t.TempDir(), "nao-existe"), "1.2.3"); err == nil {
		t.Fatal("missing binary accepted")
	}
}

func TestRefusesTagThatIsNotTheLatest(t *testing.T) {
	e := newEnv(t)
	e.release(t)
	if err := e.svc.Prepare(context.Background(), "v9.9.9"); statusOf(err) != 400 {
		t.Fatalf("other tag: %v", err)
	}
	e.svc.current = "1.2.3"
	if err := e.svc.Prepare(context.Background(), "v1.2.3"); statusOf(err) != 409 {
		t.Fatalf("same version: %v", err)
	}
}

func TestContainerIsUnsupported(t *testing.T) {
	e := newEnv(t)
	e.release(t)
	e.svc.inContainer = func() bool { return true }
	sup := e.svc.Support()
	if sup.OK || !strings.Contains(sup.Reason, "container") || !strings.Contains(sup.Reason, "imagem") {
		t.Fatalf("support: %+v", sup)
	}
	if err := e.svc.Prepare(context.Background(), "v1.2.3"); statusOf(err) != 409 {
		t.Fatalf("prepare: %v", err)
	}
	if err := e.svc.Apply(context.Background(), "v1.2.3", ApplyNow, "ana"); statusOf(err) != 409 {
		t.Fatalf("apply: %v", err)
	}
	if st := e.svc.Status(context.Background(), false); st.Latest != nil || st.Support.OK {
		t.Fatalf("status must not query releases in a container: %+v", st)
	}
	e.svc.check(context.Background())
	if len(e.notifier.list()) != 0 || e.gh.listed != 0 {
		t.Fatal("containers get no update notices")
	}
}

func TestUnwritableDirectoryIsUnsupported(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	e := newEnv(t)
	dir := filepath.Dir(e.exe)
	os.Chmod(dir, 0o555)
	defer os.Chmod(dir, 0o755)
	if sup := e.svc.Support(); sup.OK || !strings.Contains(sup.Reason, dir) {
		t.Fatalf("support: %+v", sup)
	}
}

func TestApplyNowRefusedWhileTestsRun(t *testing.T) {
	for name, state := range map[string]func(*fakeQueue){
		"rodando": func(q *fakeQueue) { q.set(true, 0) },
		"na fila": func(q *fakeQueue) { q.set(false, 2) },
	} {
		e := newEnv(t)
		e.prepare(t)
		state(e.queue)
		err := e.svc.Apply(context.Background(), "v1.2.3", ApplyNow, "ana")
		if statusOf(err) != 409 || !strings.Contains(err.Error(), "teste") {
			t.Fatalf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(e.exe); string(b) != "binario-velho" {
			t.Fatalf("%s: binary replaced", name)
		}
		if _, statErr := os.Stat(markerFile(e.svc.Root)); statErr == nil || len(e.backups) != 0 {
			t.Fatalf("%s: marker or backup written", name)
		}
		if e.svc.Busy() {
			t.Fatalf("%s: still busy after refusal", name)
		}
	}
}

func TestApplyRequiresPreparation(t *testing.T) {
	e := newEnv(t)
	e.release(t)
	if err := e.svc.Apply(context.Background(), "v1.2.3", ApplyNow, "ana"); statusOf(err) != 409 || !strings.Contains(err.Error(), "Preparar") {
		t.Fatalf("err = %v", err)
	}
	if err := e.svc.Apply(context.Background(), "v1.2.3", "depois", "ana"); statusOf(err) != 400 {
		t.Fatalf("bad moment: %v", err)
	}
}

func TestApplyNowInstallsAndRestarts(t *testing.T) {
	e := newEnv(t)
	e.prepare(t)
	if err := e.svc.Apply(context.Background(), "v1.2.3", ApplyNow, "ana"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("no restart")
	}
	if b, _ := os.ReadFile(e.exe); string(b) != "binario-novo versao=1.2.3" {
		t.Fatalf("exe = %q", b)
	}
	if b, _ := os.ReadFile(e.exe + ".anterior"); string(b) != "binario-velho" {
		t.Fatalf("previous = %q", b)
	}
	if info, _ := os.Stat(e.exe); info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v", info.Mode())
	}
	if len(e.backups) != 1 || e.backups[0] != "pre-1.2.3" {
		t.Fatalf("backups = %v", e.backups)
	}
	var m Marker
	if ok, err := readJSON(markerFile(e.svc.Root), &m); !ok || err != nil {
		t.Fatalf("marker: %v %v", ok, err)
	}
	if m.Target != "1.2.3" || m.Previous != "0.1.0" || m.Executable != e.exe || m.PreviousBinary != e.exe+".anterior" || m.PreviousSchema != 7 || m.Attempts != 0 || m.By != "ana" || !strings.HasSuffix(m.Backup, "lab-pre-1.2.3.db") {
		t.Fatalf("marker = %+v", m)
	}
	if len(e.queue.freezes) != 1 || e.queue.freezes[0] || e.queue.released != 0 {
		t.Fatalf("freeze must stay until the restart: %+v", e.queue)
	}
}

func TestApplyAbortsWhenBackupFails(t *testing.T) {
	e := newEnv(t)
	e.prepare(t)
	e.svc.Backup = func(context.Context, string) (string, error) { return "", errors.New("disco cheio") }
	err := e.svc.Apply(context.Background(), "v1.2.3", ApplyNow, "ana")
	if err == nil || !strings.Contains(err.Error(), "disco cheio") {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(e.exe); string(b) != "binario-velho" {
		t.Fatal("binary replaced without backup")
	}
	if e.queue.released != 1 || e.svc.Busy() {
		t.Fatalf("freeze not released: %+v", e.queue)
	}
	if _, statErr := os.Stat(markerFile(e.svc.Root)); statErr == nil {
		t.Fatal("marker left behind")
	}
}

func TestApplyDetectsTamperedPreparedBinary(t *testing.T) {
	e := newEnv(t)
	e.prepare(t)
	os.WriteFile(filepath.Join(e.svc.tagDir("v1.2.3"), "lab-carga"), []byte("adulterado versao=1.2.3"), 0o755)
	if err := e.svc.Apply(context.Background(), "v1.2.3", ApplyNow, "ana"); statusOf(err) != 409 {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(e.exe); string(b) != "binario-velho" {
		t.Fatal("tampered binary installed")
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestDrainThenApply(t *testing.T) {
	e := newEnv(t)
	e.prepare(t)
	e.queue.set(true, 2)
	if err := e.svc.Apply(context.Background(), "v1.2.3", ApplyAfterTest, "ana"); err != nil {
		t.Fatal(err)
	}
	if st := e.svc.Status(context.Background(), false); st.Scheduled == nil || st.Scheduled.Tag != "v1.2.3" || st.Scheduled.By != "ana" {
		t.Fatalf("status: %+v", st.Scheduled)
	}
	if err := e.svc.Apply(context.Background(), "v1.2.3", ApplyAfterTest, "bia"); statusOf(err) != 409 {
		t.Fatalf("second schedule: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if b, _ := os.ReadFile(e.exe); string(b) != "binario-velho" {
		t.Fatal("applied while a test was running")
	}
	e.queue.mu.Lock()
	drains := e.queue.drains
	e.queue.mu.Unlock()
	if drains != 1 {
		t.Fatalf("drains = %d", drains)
	}
	// The running test ends; the two queued ones stay queued.
	e.queue.set(false, 2)
	select {
	case <-e.restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("no restart")
	}
	if b, _ := os.ReadFile(e.exe); string(b) != "binario-novo versao=1.2.3" {
		t.Fatalf("exe = %q", b)
	}
	if len(e.queue.freezes) != 1 || !e.queue.freezes[0] {
		t.Fatalf("freeze must allow queued runs: %v", e.queue.freezes)
	}
	if e.queue.released != 0 || e.queue.drains != 1 {
		t.Fatalf("drain and freeze stay until the restart: %+v", e.queue)
	}
	if st := e.svc.Status(context.Background(), false); st.Scheduled != nil || !st.Applying {
		t.Fatalf("status: %+v", st)
	}
}

func TestCancelScheduledUpdate(t *testing.T) {
	e := newEnv(t)
	e.prepare(t)
	e.queue.set(true, 0)
	if err := e.svc.Apply(context.Background(), "v1.2.3", ApplyAfterTest, "ana"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Cancel(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "drain released", func() bool {
		e.queue.mu.Lock()
		defer e.queue.mu.Unlock()
		return e.queue.drains == 0 && !e.svc.Busy()
	})
	e.queue.set(false, 0)
	time.Sleep(30 * time.Millisecond)
	if b, _ := os.ReadFile(e.exe); string(b) != "binario-velho" {
		t.Fatal("canceled update applied")
	}
	if len(e.notifier.list()) != 0 {
		t.Fatalf("cancel must not notify: %v", e.notifier.list())
	}
	if err := e.svc.Cancel(); statusOf(err) != 409 {
		t.Fatalf("nothing scheduled: %v", err)
	}
}

func TestScheduledUpdateFailureNotifiesAndReleases(t *testing.T) {
	e := newEnv(t)
	e.prepare(t)
	e.svc.Backup = func(context.Context, string) (string, error) { return "", errors.New("sem espaço") }
	e.queue.set(true, 0)
	if err := e.svc.Apply(context.Background(), "v1.2.3", ApplyAfterTest, "ana"); err != nil {
		t.Fatal(err)
	}
	e.queue.set(false, 0)
	waitFor(t, "failure", func() bool { return len(e.notifier.list()) == 1 })
	if n := e.notifier.list()[0]; !strings.Contains(n, "mantenedor|atualizacao_falhou|") || !strings.Contains(n, "sem espaço") {
		t.Fatalf("notification: %s", n)
	}
	waitFor(t, "released", func() bool {
		e.queue.mu.Lock()
		defer e.queue.mu.Unlock()
		return e.queue.drains == 0 && e.queue.released == 1 && !e.svc.Busy()
	})
}

func TestCheckNotifiesOncePerTag(t *testing.T) {
	e := newEnv(t)
	e.release(t)
	e.svc.check(context.Background())
	e.svc.check(context.Background())
	items := e.notifier.list()
	if len(items) != 1 || items[0] != "mantenedor|atualizacao|Nova versão v1.2.3 disponível|/servidor" {
		t.Fatalf("notifications: %v", items)
	}
	// Remembered across restarts.
	fresh := newEnv(t)
	fresh.release(t)
	fresh.svc.Root = e.svc.Root
	fresh.svc.check(context.Background())
	if len(fresh.notifier.list()) != 0 {
		t.Fatal("notified again after restart")
	}
	// A newer tag is announced.
	archive := makeTarGz(t, tarEntry{name: "lab-carga", body: "x"})
	e.gh.publish("v1.3.0", archive, sha(archive))
	e.svc.check(context.Background())
	if items := e.notifier.list(); len(items) != 2 || !strings.Contains(items[1], "v1.3.0") {
		t.Fatalf("notifications: %v", items)
	}
	// Already up to date: silent.
	e.svc.current = "1.3.0"
	e.svc.check(context.Background())
	if len(e.notifier.list()) != 2 {
		t.Fatal("notified for the installed version")
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		tag, current string
		want         bool
	}{
		{"v1.2.3", "1.2.2", true}, {"v1.2.3", "1.2.3", false}, {"v1.2.3", "1.10.0", false},
		{"v1.10.0", "1.9.9", true}, {"v1.2.3", "dev", true}, {"nightly", "1.0.0", false},
	} {
		if got := Newer(c.tag, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.tag, c.current, got)
		}
	}
}

// startup confirmation and rollback

func writeMarker(t *testing.T, root string, m Marker) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(markerFile(root)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(markerFile(root), m); err != nil {
		t.Fatal(err)
	}
}

func markerExists(root string) bool {
	_, err := os.Stat(markerFile(root))
	return err == nil
}

func TestBeginConfirmClearsMarkerAndAnnounces(t *testing.T) {
	root := t.TempDir()
	writeMarker(t, root, Marker{Target: "1.2.3", Previous: "0.1.0"})
	g, err := Begin(root, "1.2.3")
	if err != nil || g == nil || g.Doomed() != nil || g.Confirmed() {
		t.Fatalf("begin: %v %v", g, err)
	}
	var m Marker
	readJSON(markerFile(root), &m)
	if m.Attempts != 1 {
		t.Fatalf("attempts = %d", m.Attempts)
	}
	if err := g.Confirm(); err != nil || !g.Confirmed() {
		t.Fatalf("confirm: %v", err)
	}
	if markerExists(root) {
		t.Fatal("marker survived the confirmation")
	}
	o, err := readOutcome(filepath.Join(root, "dados", "atualizacao"))
	if err != nil || o == nil || !o.OK || o.Version != "1.2.3" || o.Previous != "0.1.0" || o.Notified {
		t.Fatalf("outcome: %+v %v", o, err)
	}
	n := &fakeNotifier{}
	s := New(root, "")
	s.Notify = n
	s.AnnounceOutcome()
	s.AnnounceOutcome()
	if items := n.list(); len(items) != 1 || items[0] != "mantenedor|atualizacao|Atualizado para v1.2.3|/servidor" {
		t.Fatalf("notifications: %v", items)
	}
	// Nothing pending later: a plain start has no guard.
	if g, err := Begin(root, "1.2.3"); g != nil || err != nil {
		t.Fatalf("second begin: %v %v", g, err)
	}
}

func TestBeginIgnoresMarkerOfAnotherVersion(t *testing.T) {
	root := t.TempDir()
	writeMarker(t, root, Marker{Target: "1.2.3"})
	if g, err := Begin(root, "0.1.0"); g != nil || err != nil {
		t.Fatalf("begin: %v %v", g, err)
	}
	if markerExists(root) {
		t.Fatal("stale marker kept")
	}
}

func TestCrashBeforeConfirmationDoomsNextStart(t *testing.T) {
	root := t.TempDir()
	writeMarker(t, root, Marker{Target: "1.2.3"})
	if g, err := Begin(root, "1.2.3"); err != nil || g.Doomed() != nil {
		t.Fatalf("first start: %v %v", g, err)
	}
	// The process died without confirming.
	g, err := Begin(root, "1.2.3")
	if err != nil || g.Doomed() == nil {
		t.Fatalf("second start must be doomed: %v %v", g, err)
	}
}

func TestInterruptedStartGivesAttemptBack(t *testing.T) {
	root := t.TempDir()
	writeMarker(t, root, Marker{Target: "1.2.3"})
	g, _ := Begin(root, "1.2.3")
	g.Interrupted()
	if g, err := Begin(root, "1.2.3"); err != nil || g.Doomed() != nil {
		t.Fatalf("a clean stop must not count as a failure: %v %v", g, err)
	}
}

func TestInterruptedKeepsNewerUpdateMarker(t *testing.T) {
	root := t.TempDir()
	writeMarker(t, root, Marker{Target: "1.2.3", CreatedAt: "a"})
	g, _ := Begin(root, "1.2.3")
	// Before confirming, a maintainer installed 1.3.0, which wrote its own marker.
	writeMarker(t, root, Marker{Target: "1.3.0", Previous: "1.2.3", CreatedAt: "b"})
	g.Interrupted()
	var m Marker
	if ok, err := readJSON(markerFile(root), &m); err != nil || !ok || m.Target != "1.3.0" {
		t.Fatalf("the newer update lost its rollback marker: %+v %v", m, err)
	}
}

func rollbackFixture(t *testing.T, schema int) (root, exe string, restored *[]string) {
	t.Helper()
	root = t.TempDir()
	exe = filepath.Join(root, "bin", "lab-carga")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("novo"), 0o755)
	os.WriteFile(exe+".anterior", []byte("velho"), 0o755)
	os.MkdirAll(filepath.Join(root, "dados"), 0o755)
	os.WriteFile(filepath.Join(root, "dados", "lab.db"), []byte("banco"), 0o600)
	writeMarker(t, root, Marker{Target: "1.2.3", Previous: "0.1.0", Executable: exe, PreviousBinary: exe + ".anterior", Backup: "/backups/pre-1.2.3.db", PreviousSchema: 7})
	restored = &[]string{}
	oldRestore, oldSchema := restoreBackup, readSchema
	restoreBackup = func(_ context.Context, _, file string) error { *restored = append(*restored, file); return nil }
	readSchema = func(context.Context, string) (int, error) { return schema, nil }
	t.Cleanup(func() { restoreBackup, readSchema = oldRestore, oldSchema })
	return root, exe, restored
}

func TestRollbackRestoresPreviousBinary(t *testing.T) {
	root, exe, restored := rollbackFixture(t, 7)
	g, err := Begin(root, "1.2.3")
	if err != nil || g == nil {
		t.Fatal(err)
	}
	if err := g.Rollback(context.Background(), errors.New("migração quebrou")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "velho" {
		t.Fatalf("exe = %q", b)
	}
	if _, err := os.Stat(exe + ".anterior"); err == nil {
		t.Fatal(".anterior should have been moved back")
	}
	if len(*restored) != 0 {
		t.Fatalf("database restored although the schema did not change: %v", *restored)
	}
	if markerExists(root) {
		t.Fatal("marker kept: the previous version would be rolled back in a loop")
	}
	o, _ := readOutcome(filepath.Join(root, "dados", "atualizacao"))
	if o == nil || o.OK || o.Version != "1.2.3" || !strings.Contains(o.Error, "migração quebrou") || o.Notified {
		t.Fatalf("outcome: %+v", o)
	}
	// The previous version tells the maintainers when it starts.
	n := &fakeNotifier{}
	s := New(root, "")
	s.Notify = n
	s.AnnounceOutcome()
	if items := n.list(); len(items) != 1 || !strings.Contains(items[0], "atualizacao_falhou") || !strings.Contains(items[0], "v1.2.3") || !strings.Contains(items[0], "v0.1.0") {
		t.Fatalf("notifications: %v", items)
	}
}

func TestRollbackRestoresDatabaseOnlyWhenSchemaChanged(t *testing.T) {
	root, exe, restored := rollbackFixture(t, 8)
	g, _ := Begin(root, "1.2.3")
	if err := g.Rollback(context.Background(), errors.New("falhou")); err != nil {
		t.Fatal(err)
	}
	if len(*restored) != 1 || (*restored)[0] != "/backups/pre-1.2.3.db" {
		t.Fatalf("restored = %v", *restored)
	}
	if b, _ := os.ReadFile(exe); string(b) != "velho" {
		t.Fatalf("exe = %q", b)
	}
}

func TestRollbackKeepsNewBinaryWhenDatabaseRestoreFails(t *testing.T) {
	root, exe, _ := rollbackFixture(t, 8)
	restoreBackup = func(context.Context, string, string) error { return errors.New("integrity_check falhou") }
	g, _ := Begin(root, "1.2.3")
	err := g.Rollback(context.Background(), errors.New("falhou"))
	if err == nil || !strings.Contains(err.Error(), "integrity_check") {
		t.Fatalf("err = %v", err)
	}
	// An old binary on a migrated database would refuse to start: keep the new one.
	if b, _ := os.ReadFile(exe); string(b) != "novo" {
		t.Fatalf("exe = %q", b)
	}
	o, _ := readOutcome(filepath.Join(root, "dados", "atualizacao"))
	if o == nil || o.OK || !strings.Contains(o.Error, "falhou") {
		t.Fatalf("outcome: %+v", o)
	}
}

func TestRollbackWithoutPreviousBinary(t *testing.T) {
	root, exe, _ := rollbackFixture(t, 7)
	os.Remove(exe + ".anterior")
	g, _ := Begin(root, "1.2.3")
	if err := g.Rollback(context.Background(), errors.New("falhou")); err == nil {
		t.Fatal("rollback without a previous binary must fail")
	}
	if b, _ := os.ReadFile(exe); string(b) != "novo" {
		t.Fatal("exe changed")
	}
}

func TestNilGuardIsInert(t *testing.T) {
	var g *Guard
	if !g.Confirmed() || g.Doomed() != nil || g.Confirm() != nil || g.Rollback(context.Background(), nil) != nil {
		t.Fatal("nil guard must do nothing")
	}
	g.Interrupted()
}

func TestDownloadAssetSize(t *testing.T) {
	e := newEnv(t)
	e.gh.publish("v1.2.3", []byte(strings.Repeat("x", 100)), strings.Repeat("0", 64))
	asset := &e.gh.releases[0].Assets[0]
	var buf bytes.Buffer
	if err := e.svc.downloadAsset(context.Background(), "v1.2.3", asset, &buf, 99); err == nil || !strings.Contains(err.Error(), "limite") {
		t.Fatalf("err = %v", err)
	}
	if err := e.svc.downloadAsset(context.Background(), "v1.2.3", asset, &buf, 100); err != nil || buf.Len() != 100 {
		t.Fatalf("exact limit: %v (%d bytes)", err, buf.Len())
	}
	asset.Size--
	if err := e.svc.downloadAsset(context.Background(), "v1.2.3", asset, &buf, 100); err == nil {
		t.Fatal("size inconsistent with canonical metadata was accepted")
	}
}

func TestSchemaVersionOfFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "lab.db")
	db, err := sql.Open("sqlite", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE schema_migrations (version uint64, dirty bool); INSERT INTO schema_migrations VALUES (12, 0)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if v, err := schemaOfFile(context.Background(), file); err != nil || v != 12 {
		t.Fatalf("version = %d, %v", v, err)
	}
	db, _ = sql.Open("sqlite", "file:"+file)
	db.Exec("UPDATE schema_migrations SET dirty=1")
	db.Close()
	if _, err := schemaOfFile(context.Background(), file); err == nil {
		t.Fatal("dirty schema accepted")
	}
}

// The fake server marshals the same structs; this pins the field names GitHub really sends.
func TestDecodesGitHubReleaseAssets(t *testing.T) {
	var list []githubRelease
	payload := `[{"tag_name":"v1.2.3","assets":[{"id":7,"name":"checksums.txt","size":204}]}]`
	if err := json.Unmarshal([]byte(payload), &list); err != nil {
		t.Fatal(err)
	}
	if a := list[0].Assets[0]; a.ID != 7 || a.Name != "checksums.txt" || a.Size != 204 {
		t.Fatalf("asset: %+v", a)
	}
}

// Concurrent readers share one fetch of the main CHANGELOG; a reader that gives up early does
// not poison the cache, and the answer serves later readers without asking GitHub again.
func TestMainChangelogSharesOneFetch(t *testing.T) {
	var hits sync.WaitGroup
	var count int
	var mu sync.Mutex
	release := make(chan struct{})
	hits.Add(1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		count++
		first := count == 1
		mu.Unlock()
		if first {
			hits.Done()
		}
		<-release
		json.NewEncoder(w).Encode(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("## [Não lançado]\n- novo\n"))})
	}))
	defer api.Close()
	s := New(t.TempDir(), "")
	s.upstream.Transport = localTransport(t, map[string]*httptest.Server{"api.github.com": api})

	impatient, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	results := make(chan error, 3)
	for range 3 {
		go func() {
			text, err := s.MainChangelog(context.Background())
			if err == nil && !strings.Contains(text, "novo") {
				err = fmt.Errorf("texto %q", text)
			}
			results <- err
		}()
	}
	hits.Wait()
	if _, err := s.MainChangelog(impatient); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("leitor sem paciência: %v", err)
	}
	close(release)
	for range 3 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.MainChangelog(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if count != 1 {
		t.Fatalf("consultas ao GitHub: %d, quer 1", count)
	}
}
