package feedback

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/database"
)

// fakeOAuth plays github.com (device flow) and api.github.com for the connection.
type fakeOAuth struct {
	mu        sync.Mutex
	polls     int
	refreshes int
	lastToken string
}

func (f *fakeOAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.ParseForm()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/login/device/code":
		fmt.Fprint(w, `{"device_code":"dc","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}`)
	case "/login/oauth/access_token":
		if r.Form.Get("grant_type") == "refresh_token" {
			if r.Form.Get("refresh_token") != fmt.Sprintf("ghr_%d", f.refreshes) {
				fmt.Fprint(w, `{"error":"bad_refresh_token","error_description":"used"}`)
				return
			}
			f.refreshes++
		} else if f.polls++; f.polls == 1 {
			fmt.Fprint(w, `{"error":"authorization_pending"}`)
			return
		}
		f.lastToken = fmt.Sprintf("ghu_%d", f.refreshes)
		fmt.Fprintf(w, `{"access_token":%q,"expires_in":28800,"refresh_token":"ghr_%d","refresh_token_expires_in":15897600}`, f.lastToken, f.refreshes)
	case "/user":
		fmt.Fprint(w, `{"login":"mantenedora"}`)
	case "/repos/equipe/lab":
		fmt.Fprint(w, `{"permissions":{"push":true}}`)
	default:
		http.NotFound(w, r)
	}
}

func TestDeviceFlowConnectAndRefresh(t *testing.T) {
	b, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err = b.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,criado_em,atualizado_em) VALUES(1,'ana','Ana','x','dev','2026','2026')`); err != nil {
		t.Fatal(err)
	}
	f := &fakeOAuth{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	s := New(b.DB, t.TempDir(), nil)
	s.apiBase, s.oauthBase = srv.URL, srv.URL
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	ctx := context.Background()

	if _, err = s.client(ctx); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("without connection: %v", err)
	}
	if _, err = s.PollConnect(ctx); !errors.Is(err, ErrNoConnect) {
		t.Fatalf("poll before start: %v", err)
	}
	code, err := s.StartConnect(ctx, 1, "Iv1.abc", "equipe/lab")
	if err != nil || code.UserCode != "ABCD-1234" {
		t.Fatal(code, err)
	}
	if status, err := s.PollConnect(ctx); status != "pendente" || err != nil {
		t.Fatalf("first poll: %q %v", status, err)
	}
	if status, err := s.PollConnect(ctx); status != "conectado" || err != nil {
		t.Fatalf("second poll: %q %v", status, err)
	}
	c, _ := s.Status()
	if c.Source != "painel" || c.Login != "mantenedora" || c.ConnectedBy != "Ana" || c.Repo != "equipe/lab" {
		t.Fatalf("status: %+v", c)
	}
	gh, err := s.client(ctx)
	if err != nil || gh.Token != "ghu_0" || f.refreshes != 0 {
		t.Fatalf("fresh token must be reused: %v %v", gh, err)
	}
	now = now.Add(8 * time.Hour) // inside the refresh margin
	if gh, err = s.client(ctx); err != nil || gh.Token != "ghu_1" || f.refreshes != 1 {
		t.Fatalf("refresh: %v %v", gh, err)
	}
	now = now.Add(8 * time.Hour)
	if gh, err = s.client(ctx); err != nil || gh.Token != "ghu_2" {
		t.Fatalf("rotated refresh token must be stored: %v %v", gh, err)
	}
	if err = s.Disconnect(); err != nil || s.Configured() {
		t.Fatal("disconnect", err)
	}
}

func TestDisconnectInvalidatesInFlightDevicePolling(t *testing.T) {
	reached := make(chan struct{})
	resume := make(chan struct{})
	s := testService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/device/code":
			fmt.Fprint(w, `{"device_code":"dc","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}`)
		case "/login/oauth/access_token":
			close(reached)
			select {
			case <-resume:
				fmt.Fprint(w, `{"access_token":"access","expires_in":28800,"refresh_token":"refresh","refresh_token_expires_in":15897600}`)
			case <-r.Context().Done():
			}
		case "/user":
			fmt.Fprint(w, `{"login":"mantenedora"}`)
		case "/repos/equipe/lab":
			fmt.Fprint(w, `{"permissions":{"push":true}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	s.apiBase, s.oauthBase = s.env.baseURL, s.env.baseURL
	s.env = nil
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.StartConnect(ctx, 1, "Iv1.abc", "equipe/lab"); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := s.PollConnect(ctx)
		result <- err
	}()
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal("poll did not reach GitHub")
	}
	if err := s.Disconnect(); err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := <-result; !errors.Is(err, ErrNoConnect) || s.Configured() {
		t.Fatalf("stale poll restored the disconnected integration: %v", err)
	}
}
