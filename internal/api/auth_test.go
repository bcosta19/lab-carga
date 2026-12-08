package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestAuthenticationAndHTTPPermissions(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.DB.Close()
	s := auth.New(l.DB.DB)
	token, err := s.SetupToken()
	if err != nil {
		t.Fatal(err)
	}
	h := (&panel{lab: l, auth: s}).routes()
	request := func(method, path, body string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://lab.local"+path, bytes.NewBufferString(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := request("GET", "/api/auth/eu", "", nil, "")
	if w.Code != 401 || !bytes.Contains(w.Body.Bytes(), []byte(`"configurar":true`)) {
		t.Fatalf("first access: %d %s", w.Code, w.Body.String())
	}
	if w = request("GET", "/api/aovivo", "", nil, ""); w.Code != 401 {
		t.Fatalf("monitor without session: %d", w.Code)
	}
	if w = request("GET", "/modelo.zip", "", nil, ""); w.Code != 401 {
		t.Fatalf("file without session: %d", w.Code)
	}
	body, _ := json.Marshal(map[string]string{"token": token, "login": "admin", "nome": "Admin", "senha": "senha123"})
	w = request("POST", "/api/auth/configurar", string(body), nil, "")
	if w.Code != 201 || len(w.Result().Cookies()) == 0 {
		t.Fatalf("setup: %d %s", w.Code, w.Body.String())
	}
	admin := w.Result().Cookies()[0]
	if !admin.HttpOnly || admin.SameSite != http.SameSiteLaxMode || admin.Secure {
		t.Fatalf("invalid cookie: %+v", admin)
	}
	if w = request("POST", "/api/auth/configurar", string(body), nil, ""); w.Code != 410 {
		t.Fatalf("repeated setup: %d", w.Code)
	}
	if w = request("POST", "/api/usuarios", `{"login":"dev","nome":"Dev","senha":"senha123","papel":"dev"}`, admin, "http://externo.invalid"); w.Code != 403 {
		t.Fatalf("CSRF: %d", w.Code)
	}
	w = request("POST", "/api/usuarios", `{"login":"dev","nome":"Dev","senha":"senha123","papel":"dev"}`, admin, "")
	if w.Code != 201 {
		t.Fatalf("create dev: %d %s", w.Code, w.Body.String())
	}
	var dev auth.User
	if err := json.Unmarshal(w.Body.Bytes(), &dev); err != nil {
		t.Fatal(err)
	}
	w = request("POST", "/api/auth/entrar", `{"login":"dev","senha":"senha123"}`, nil, "")
	if w.Code != 200 || len(w.Result().Cookies()) == 0 {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	cookieDev := w.Result().Cookies()[0]
	if w = request("GET", "/api/usuarios", "", cookieDev, ""); w.Code != 403 {
		t.Fatalf("dev listing users: %d", w.Code)
	}
	if w = request("DELETE", "/api/projetos/p", "", cookieDev, ""); w.Code != 404 {
		t.Fatalf("dev deleting missing project: %d", w.Code)
	}
	e := &lab.Run{ID: "20261101-000000-teste", Upload: "e", Project: "P", UserID: dev.ID, Requester: dev.Name, Status: lab.StatusQueued, CreatedAt: time.Now()}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateUser("outro", "Outro", "senha123", "dev")
	if err != nil {
		t.Fatal(err)
	}
	tokenOther, _, err := s.Login(other.Login, "senha123", "127.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	if w = request("POST", "/api/execucoes/"+e.ID+"/cancelar", "", &http.Cookie{Name: "lab_sessao", Value: tokenOther}, ""); w.Code != 403 {
		t.Fatalf("other dev canceling: %d", w.Code)
	}
	reportPath := "/api/execucoes/" + e.ID + "/relatorio/regerar"
	if w := request("POST", reportPath, "", &http.Cookie{Name: "lab_sessao", Value: tokenOther}, ""); w.Code != 403 {
		t.Fatalf("other dev regenerating: %d", w.Code)
	}
	if w := request("POST", reportPath, "", cookieDev, ""); w.Code != 409 {
		t.Fatalf("owner regenerating before completion: %d", w.Code)
	}
	l.Enqueue(e.ID)
	if w = request("POST", "/api/execucoes/"+e.ID+"/cancelar", "", cookieDev, ""); w.Code != 204 {
		t.Fatalf("owner canceling: %d %s", w.Code, w.Body.String())
	}
	e.ID = "20261101-000001-teste"
	e.UserID = 0
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	l.Enqueue(e.ID)
	if w = request("POST", "/api/execucoes/"+e.ID+"/cancelar", "", cookieDev, ""); w.Code != 403 {
		t.Fatalf("dev canceling legacy run: %d", w.Code)
	}
	if w = request("POST", "/api/execucoes/"+e.ID+"/cancelar", "", admin, ""); w.Code != 204 {
		t.Fatalf("admin canceling: %d %s", w.Code, w.Body.String())
	}
	if w = request("POST", "/api/auth/sair", "", cookieDev, ""); w.Code != 204 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w = request("GET", "/api/auth/eu", "", cookieDev, ""); w.Code != 401 {
		t.Fatalf("session after logout: %d", w.Code)
	}
}
