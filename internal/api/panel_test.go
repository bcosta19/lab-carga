package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
)

// The API, static files served by Go, and the SPA share the same URL space:
// each request must reach the right handler (and routes must register without conflict).
func TestPanelRoutes(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.DB.Close()
	service := auth.New(l.DB.DB)
	_, err = service.CreateUser("admin", "Admin", "senha123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := service.Login("admin", "senha123", "127.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	h := (&panel{lab: l, auth: service}).routes()
	cases := []struct {
		method, url string
		status      int
		contentType string // expected Content-Type prefix
	}{
		{"GET", "/api/execucoes", 200, "application/json"},
		{"GET", "/api/nao-existe", 404, "application/json"},
		{"GET", "/api/execucoes/20990101-000000-x", 404, "application/json"},
		{"GET", "/execucoes/20990101-000000-x/log", 404, "text/plain"},
		// SPA page: resolved by Vue router (without build, warns to compile).
		{"GET", "/execucoes/20990101-000000-x", 0, ""},
		{"GET", "/projetos/abc", 0, ""},
		{"POST", "/gancho/nao-existe", 404, "text/plain"},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(c.method, c.url, nil)
		req.AddCookie(&http.Cookie{Name: "lab_sessao", Value: token})
		h.ServeHTTP(w, req)
		if c.status == 0 {
			// index.html (200) after build; 503 explaining build before it.
			if w.Code != http.StatusOK && w.Code != http.StatusServiceUnavailable {
				t.Errorf("%s %s: HTTP %d, expected SPA", c.method, c.url, w.Code)
			}
			continue
		}
		if w.Code != c.status || !strings.HasPrefix(w.Header().Get("Content-Type"), c.contentType) {
			t.Errorf("%s %s: HTTP %d %q, expected %d %q", c.method, c.url, w.Code, w.Header().Get("Content-Type"), c.status, c.contentType)
		}
	}
}

func TestRunArtifactsAreConstrained(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	run := &lab.Run{ID: "20261101-000000-arquivos", Status: lab.StatusDone, CreatedAt: time.Now()}
	if err := l.Save(run); err != nil {
		t.Fatal(err)
	}
	dir := l.RunDir(run.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"nivel.html": "<title>Resumo</title>", "coleta.json": "{}"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("coleta.json", filepath.Join(dir, "atalho.json")); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{id}/{nome}", (&panel{lab: l}).file)
	for _, c := range []struct {
		name, contentType string
		status            int
	}{
		{"nivel.html", "text/html; charset=utf-8", 200},
		{"coleta.json", "application/json", 200},
		{"atalho.json", "text/plain; charset=utf-8", 404},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/"+run.ID+"/"+c.name, nil))
		if w.Code != c.status || w.Header().Get("Content-Type") != c.contentType {
			t.Fatalf("%s: HTTP %d, tipo %q", c.name, w.Code, w.Header().Get("Content-Type"))
		}
		if c.name == "nivel.html" {
			csp := w.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "sandbox allow-scripts;") || strings.Contains(csp, "allow-same-origin") {
				t.Fatalf("HTML fora da sandbox: %q", csp)
			}
		}
	}
}

func TestWebhookAuthorized(t *testing.T) {
	body := []byte(`{"ref":"refs/heads/main"}`)
	mac := hmac.New(sha256.New, []byte("segredo"))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	r := httptest.NewRequest("POST", "/gancho/x", bytes.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", sig)
	if !webhookAuthorized(r, body, "segredo") {
		t.Error("GitHub signature rejected")
	}
	if !webhookAuthorized(httptest.NewRequest("POST", "/gancho/x?token=segredo", nil), nil, "segredo") {
		t.Error("token in URL rejected")
	}
	r = httptest.NewRequest("POST", "/gancho/x", nil)
	r.Header.Set("X-Gitlab-Token", "segredo")
	if !webhookAuthorized(r, nil, "segredo") {
		t.Error("GitLab token rejected")
	}
	if webhookAuthorized(httptest.NewRequest("POST", "/gancho/x?token=errado", nil), nil, "segredo") {
		t.Error("wrong token accepted")
	}
	r = httptest.NewRequest("POST", "/gancho/x", nil)
	r.Header.Set("X-Hub-Signature-256", sig)
	if webhookAuthorized(r, []byte("outro corpo"), "segredo") {
		t.Error("signature of different body accepted")
	}
}

func TestPushBranch(t *testing.T) {
	for _, tc := range []struct {
		provider, body, branch string
	}{
		{"GitHub", `{"ref":"refs/heads/main"}`, "main"},
		{"GitLab", `{"object_kind":"push","ref":"refs/heads/feature/login"}`, "feature/login"},
		{"Gitea", `{"ref":"refs/heads/develop"}`, "develop"},
		{"tag", `{"ref":"refs/tags/v1"}`, ""},
		{"invalid", `{`, ""},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			if got := pushBranch([]byte(tc.body)); got != tc.branch {
				t.Errorf("branch = %q; expected %q", got, tc.branch)
			}
		})
	}
}
