package api

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/notify"
	"github.com/bcosta19/lab-carga/internal/system"
)

func TestRevocationClosesBrowserEventStreams(t *testing.T) {
	for _, tc := range []struct {
		name string
		demo bool
	}{
		{"session logout", false},
		{"demo account disabled", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l, err := lab.LoadLab(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			l.Demo = tc.demo
			s := auth.New(l.DB.DB)
			u, err := s.CreateUser("dev", "Dev", "senha123", "dev")
			if err != nil {
				t.Fatal(err)
			}
			token, _, err := s.Login(u.Login, "senha123", "127.0.0.1", "")
			if err != nil {
				t.Fatal(err)
			}
			p := &panel{lab: l, auth: s, monitor: system.New(system.Config{}), notify: notify.New(l.DB.DB), internalToken: "test-internal-token"}
			server := httptest.NewServer(p.routes())
			defer server.Close()
			client := server.Client()
			client.Timeout = sseRevalidationInterval + sseValidationTimeout + sseWriteTimeout + 3*time.Second
			open := func(path string, cookie *http.Cookie, bearer string) *http.Response {
				t.Helper()
				req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				if cookie != nil {
					req.AddCookie(cookie)
				}
				if bearer != "" {
					req.Header.Set("Authorization", "Bearer "+bearer)
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
					resp.Body.Close()
					t.Fatalf("%s: expected event stream, got HTTP %d", path, resp.StatusCode)
				}
				return resp
			}
			cookie := &http.Cookie{Name: "lab_sessao", Value: token}
			if tc.demo {
				cookie.Name = "lab_demo_sessao"
			}
			paths := []string{"/api/aovivo"}
			run := &lab.Run{ID: "20261101-000000-teste", Project: "P", Status: lab.StatusQueued, CreatedAt: time.Now()}
			if !tc.demo {
				if err := l.Save(run); err != nil {
					t.Fatal(err)
				}
				paths = append(paths, "/api/notificacoes/eventos", "/api/execucoes/"+run.ID+"/eventos")
			}
			streams := make(map[string]*http.Response, len(paths))
			for _, path := range paths {
				resp := open(path, cookie, "")
				defer resp.Body.Close()
				streams[path] = resp
			}

			var internal *bufio.Scanner
			if !tc.demo {
				resp := open("/api/interno/aovivo", nil, p.internalToken)
				defer resp.Body.Close()
				internal = bufio.NewScanner(resp.Body)
				readSSEState(t, internal)
			}
			if tc.demo {
				if _, err := l.DB.DB.Exec("UPDATE usuarios SET ativo=0 WHERE id=?", u.ID); err != nil {
					t.Fatal(err)
				}
			} else if err := s.Logout(token); err != nil {
				t.Fatal(err)
			}
			for path, resp := range streams {
				if _, err := io.Copy(io.Discard, resp.Body); err != nil {
					t.Errorf("%s did not end normally after revocation: %v", path, err)
				}
			}
			if internal != nil {
				if err := l.Save(run); err != nil {
					t.Fatal(err)
				}
				readSSEState(t, internal)
			}
		})
	}
}

func readSSEState(t *testing.T, stream *bufio.Scanner) {
	t.Helper()
	for stream.Scan() {
		if stream.Text() == "event: estado" {
			return
		}
	}
	t.Fatalf("internal event stream ended: %v", stream.Err())
}
