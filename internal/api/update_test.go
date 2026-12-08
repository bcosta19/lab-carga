package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/update"
)

func TestUpdateRoutes(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.DB.Close()
	s := auth.New(l.DB.DB)
	login := func(name, role string, maintainer bool) *http.Cookie {
		u, err := s.CreateUser(name, name, "senha123", role)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetMaintainer(u.ID, maintainer); err != nil {
			t.Fatal(err)
		}
		token, _, err := s.Login(name, "senha123", "127.0.0.1", "")
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: "lab_sessao", Value: token}
	}
	maintainer := login("mantenedora", "dev", true)
	admin := login("admin", "admin", false)

	u := update.New(l.Root, "")
	u.Queue = l
	p := &panel{lab: l, auth: s, updates: u}
	h := p.routes()
	request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://lab.local"+path, bytes.NewReader([]byte(body)))
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	for _, c := range []struct{ method, path string }{
		{"GET", "/api/servidor/atualizacao"},
		{"POST", "/api/servidor/atualizacao/preparar"},
		{"POST", "/api/servidor/atualizacao/aplicar"},
		{"DELETE", "/api/servidor/atualizacao/agendada"},
	} {
		if w := request(c.method, c.path, `{}`, admin); w.Code != 403 {
			t.Errorf("%s %s as admin without the maintainer flag: %d", c.method, c.path, w.Code)
		}
	}
	w := request("GET", "/api/servidor/atualizacao", "", maintainer)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `"suporte":{"ok":false`) || !strings.Contains(body, `"fila":[]`) || !strings.Contains(body, `"executando":null`) || !strings.Contains(body, `"notas":[]`) {
		t.Fatalf("status: %d %s", w.Code, body)
	}
	// A panel without a managed executable cannot prepare or apply a release.
	if w := request("POST", "/api/servidor/atualizacao/preparar", `{"tag":"v1.0.0"}`, maintainer); w.Code != 409 {
		t.Fatalf("prepare without executable: %d %s", w.Code, w.Body.String())
	}
	if w := request("POST", "/api/servidor/atualizacao/aplicar", `{"tag":"v1.0.0","quando":"agora"}`, maintainer); w.Code != 409 {
		t.Fatalf("apply without executable: %d", w.Code)
	}
	if w := request("DELETE", "/api/servidor/atualizacao/agendada", "", maintainer); w.Code != 409 {
		t.Fatalf("cancel without schedule: %d", w.Code)
	}
	if w := request("POST", "/api/servidor/atualizacao/aplicar", `lixo`, maintainer); w.Code != 400 {
		t.Fatalf("invalid body: %d", w.Code)
	}

	p.updates = nil
	if w := request("GET", "/api/servidor/atualizacao", "", maintainer); w.Code != 503 {
		t.Fatalf("without service: %d", w.Code)
	}
}

func TestReleaseNotes(t *testing.T) {
	blocks := releaseNotes("Resumo da versão.\n\n### Adicionado\n- Atualização pelo painel.\n- Aviso de nova versão.\n\n### Corrigido\n- Um erro `x`.\n")
	var got []string
	for _, b := range blocks {
		got = append(got, b.Type+":"+b.Text+strings.Join(b.Items, "|"))
	}
	want := []string{"paragrafo:Resumo da versão.", "paragrafo:Adicionado:", "lista:Atualização pelo painel.|Aviso de nova versão.", "paragrafo:Corrigido:", "lista:Um erro `x`."}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("blocks:\n%s", strings.Join(got, "\n"))
	}
	if blocks := releaseNotes(""); blocks == nil || len(blocks) != 0 {
		t.Fatalf("empty notes: %#v", blocks)
	}
}
