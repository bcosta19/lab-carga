package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestDemoSessionsKeepRealCookiesAndPermissions(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Demo = true
	if err := SeedDemo(l); err != nil {
		t.Fatal(err)
	}
	h := (&panel{lab: l, auth: auth.New(l.DB.DB)}).routes()
	request := func(method, path, body string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:8090"+path, bytes.NewBufferString(body))
		r.AddCookie(&http.Cookie{Name: "lab_sessao", Value: "real-session-must-survive"})
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		for _, c := range w.Result().Cookies() {
			if c.Name == "lab_sessao" {
				t.Fatal("demo overwrote the real panel session cookie")
			}
		}
		return w
	}
	w := request("GET", "/api/auth/eu", "", nil, "")
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"login":"ana"`)) {
		t.Fatalf("demo entry: %d %s", w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()[0]
	if cookie.Name != "lab_demo_sessao" || !cookie.HttpOnly {
		t.Fatalf("demo cookie: %+v", cookie)
	}
	if w := request("GET", "/api/usuarios", "", cookie, ""); w.Code != 403 {
		t.Fatalf("developer accessed users: %d %s", w.Code, w.Body.String())
	}
	w = request("POST", "/api/demo/sessao", `{"login":"diego"}`, cookie, "http://external.invalid")
	if w.Code != 403 {
		t.Fatalf("cross-origin role switch: %d", w.Code)
	}
	w = request("POST", "/api/demo/sessao", `{"login":"diego"}`, cookie, "")
	if w.Code != 200 {
		t.Fatalf("switch to admin: %d %s", w.Code, w.Body.String())
	}
	adminCookie := w.Result().Cookies()[0]
	if w := request("GET", "/api/usuarios", "", cookie, ""); w.Code != 401 {
		t.Fatalf("previous persona session survived switch: %d", w.Code)
	}
	if w := request("GET", "/api/usuarios", "", adminCookie, ""); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("fabio")) {
		t.Fatalf("pending access request: %d %s", w.Code, w.Body.String())
	}
	if w := request("POST", "/api/projetos", `{"repo":"https://external.invalid/repo"}`, adminCookie, ""); w.Code != 403 {
		t.Fatalf("demo allowed external repository: %d", w.Code)
	}
	w = request("PUT", "/api/projetos/demo-store", `{"nome":"Loja","repo":"https://externo.invalid/equipe/outro.git","branch_padrao":"main","banco":"mysql"}`, adminCookie, "")
	if w.Code != 204 {
		t.Fatalf("demo edit: %d %s", w.Code, w.Body.String())
	}
	pr, err := l.LoadProject("demo-store")
	if err != nil || pr.Repo != "https://example.invalid/demo/loja-aurora.git" || pr.Name != "Loja" {
		t.Fatalf("demo alterou o remoto em vez de só os dados locais: %+v, %v", pr, err)
	}
	w = request("POST", "/api/demo/sessao", `{"login":"elisa"}`, adminCookie, "")
	if w.Code != 200 {
		t.Fatalf("switch to maintainer: %d %s", w.Code, w.Body.String())
	}
	maintainerCookie := w.Result().Cookies()[0]
	if w := request("GET", "/api/servidor/atualizacao?verificar=1", "", maintainerCookie, ""); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"ok":false`)) {
		t.Fatalf("demo update status: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/github/conectar", "/api/servidor/atualizacao/aplicar", "/api/servidor/estado/aplicar"} {
		if w := request("POST", path, `{}`, maintainerCookie, ""); w.Code != 403 {
			t.Fatalf("demo allowed %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := request("GET", "/api/usuarios", "", maintainerCookie, ""); w.Code != 403 {
		t.Fatalf("maintainer gained admin permissions: %d", w.Code)
	}
}

func TestOrdinaryPanelCannotSwitchDemoPersona(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	h := (&panel{lab: l, auth: auth.New(l.DB.DB)}).routes()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/demo/sessao", bytes.NewBufferString(`{"login":"diego"}`)))
	if w.Code == 200 || len(w.Result().Cookies()) != 0 {
		t.Fatalf("ordinary panel issued demo session: %d %s", w.Code, w.Body.String())
	}
}
