package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestInternalLiveRequiresToken(t *testing.T) {
	p := &panel{internalToken: "segredo"}
	for _, tc := range []struct {
		token  string
		status int
	}{
		{"", http.StatusUnauthorized},
		{"Bearer incorreto", http.StatusUnauthorized},
		{"Bearer segredo", http.StatusServiceUnavailable},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/interno/aovivo", nil)
		req.Header.Set("Authorization", tc.token)
		resp := httptest.NewRecorder()
		p.routes().ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Fatalf("token %q: status %d, expected %d", tc.token, resp.Code, tc.status)
		}
	}
}

func TestDrainAndHealth(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.DB.Close()
	p := &panel{lab: l, internalToken: "segredo"}
	s := httptest.NewServer(p.routes())
	defer s.Close()

	resp, err := http.Post(s.URL+"/api/interno/drenar", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without token: %d", resp.StatusCode)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+"/api/interno/drenar", nil)
	req.Header.Set("Authorization", "Bearer segredo")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	for _, expected := range []string{"drenando", "ocioso"} {
		if !lines.Scan() || lines.Text() != expected {
			t.Fatalf("expected line %q, received %q", expected, lines.Text())
		}
	}
	health, err := http.Get(s.URL + "/api/saude")
	if err != nil {
		t.Fatal(err)
	}
	defer health.Body.Close()
	var data struct {
		OK       bool `json:"ok"`
		Draining bool `json:"drenando"`
	}
	if err := json.NewDecoder(health.Body).Decode(&data); err != nil {
		t.Fatal(err)
	}
	if !data.OK || !data.Draining {
		t.Fatalf("incorrect health: %+v", data)
	}
	cancel()
}
