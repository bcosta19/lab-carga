package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
)

// Creating with the link only, one project per repository, joining, and permissions.
func TestProjectOwnershipAndMembers(t *testing.T) {
	fakeGit := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeGit, "git"), []byte("#!/bin/sh\nprintf 'ref: refs/heads/producao\\tHEAD\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeGit+string(os.PathListSeparator)+os.Getenv("PATH"))
	const origin = "https://gitlab.local/equipe/loja.git"
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.DB.Close()
	s := auth.New(l.DB.DB)
	h := (&panel{lab: l, auth: s}).routes()
	login := func(name, role string) (*http.Cookie, auth.User) {
		u, err := s.CreateUser(name, name, "senha123", role)
		if err != nil {
			t.Fatal(err)
		}
		token, _, err := s.Login(name, "senha123", "127.0.0.1", "")
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: "lab_sessao", Value: token}, u
	}
	admin, _ := login("admin", "admin")
	ana, anaUser := login("ana", "dev")
	bia, biaUser := login("bia", "dev")
	request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://lab.local"+path, bytes.NewBufferString(body))
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	decode := func(w *httptest.ResponseRecorder, v any) {
		t.Helper()
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			t.Fatalf("%s: %v", w.Body.String(), err)
		}
	}

	if w := request("POST", "/api/projetos", `{"repo":"file:///opt/loja.git"}`, ana); w.Code != 422 {
		t.Fatalf("repositório local aceito pela API: %d %s", w.Code, w.Body.String())
	}
	w := request("POST", "/api/projetos", `{"repo":"`+origin+`"}`, ana)
	if w.Code != 201 {
		t.Fatalf("criar: %d %s", w.Code, w.Body.String())
	}
	var created struct{ ID string }
	decode(w, &created)
	pr, err := l.LoadProject(created.ID)
	if err != nil || pr.Name != "loja" || pr.DefaultBranch != "producao" || pr.DB != "mysql" || !pr.DetectDB || pr.OwnerID != anaUser.ID || !pr.IsMember(anaUser.ID) {
		t.Fatalf("projeto criado: %+v, %v", pr, err)
	}

	w = request("POST", "/api/projetos", `{"repo":"`+origin+`/"}`, bia)
	var conflict struct {
		Erro    string `json:"erro"`
		Projeto string `json:"projeto"`
		Membro  bool   `json:"membro"`
	}
	decode(w, &conflict)
	if w.Code != 409 || conflict.Projeto != pr.ID || conflict.Erro == "" || conflict.Membro {
		t.Fatalf("repositório repetido: %d %s", w.Code, w.Body.String())
	}

	settings := `{"nome":"Loja","repo":"` + origin + `","branch_padrao":"producao","acompanhar":["producao"],"banco":"pgsql","intervalo_min":5}`
	if w = request("PUT", "/api/projetos/"+pr.ID, settings, bia); w.Code != 403 {
		t.Fatalf("não membro editando: %d", w.Code)
	}
	if w = request("DELETE", "/api/projetos/"+pr.ID+"/montagem", "", bia); w.Code != 403 {
		t.Fatalf("não membro removendo montagem: %d", w.Code)
	}
	var page struct {
		Projeto struct {
			Segredo string `json:"segredo"`
		} `json:"projeto"`
		Gancho     string       `json:"gancho"`
		Dono       *memberJSON  `json:"dono"`
		Membros    []memberJSON `json:"membros"`
		PodeEditar bool         `json:"pode_editar"`
	}
	w = request("GET", "/api/projetos/"+pr.ID, "", bia)
	decode(w, &page)
	if w.Code != 200 || page.Gancho != "" || page.Projeto.Segredo != "" || page.PodeEditar || page.Dono == nil || page.Dono.Login != "ana" || len(page.Membros) != 1 {
		t.Fatalf("visão de não membro: %d %s", w.Code, w.Body.String())
	}
	var list struct {
		Projetos []struct {
			ID      string `json:"id"`
			Meu     bool   `json:"meu"`
			Segredo string `json:"segredo"`
		} `json:"projetos"`
	}
	decode(request("GET", "/api/projetos", "", bia), &list)
	if len(list.Projetos) != 1 || list.Projetos[0].Meu || list.Projetos[0].Segredo != "" {
		t.Fatalf("lista para não membro: %+v", list)
	}

	if w = request("POST", "/api/projetos/"+pr.ID+"/participar", "", bia); w.Code != 204 {
		t.Fatalf("participar: %d %s", w.Code, w.Body.String())
	}
	if w = request("PUT", "/api/projetos/"+pr.ID, settings, bia); w.Code != 204 {
		t.Fatalf("membro editando: %d %s", w.Code, w.Body.String())
	}
	if pr, _ = l.LoadProject(pr.ID); pr.DB != "pgsql" || pr.DetectDB {
		t.Fatalf("banco escolhido: %+v", pr)
	}
	w = request("GET", "/api/projetos/"+pr.ID, "", bia)
	decode(w, &page)
	if page.Gancho == "" || !page.PodeEditar || len(page.Membros) != 2 {
		t.Fatalf("visão de membro: %s", w.Body.String())
	}
	decode(request("GET", "/api/projetos", "", bia), &list)
	if !list.Projetos[0].Meu {
		t.Fatalf("lista para membro: %+v", list)
	}

	if w = request("POST", "/api/projetos/"+pr.ID+"/membros", `{"login":"admin"}`, bia); w.Code != 403 {
		t.Fatalf("membro adicionando outro: %d", w.Code)
	}
	if w = request("DELETE", "/api/projetos/"+pr.ID, "", bia); w.Code != 403 {
		t.Fatalf("membro removendo projeto: %d", w.Code)
	}
	if w = request("DELETE", "/api/projetos/"+pr.ID+"/membros/"+strconv.FormatInt(biaUser.ID, 10), "", bia); w.Code != 204 {
		t.Fatalf("membro saindo: %d %s", w.Code, w.Body.String())
	}
	if w = request("POST", "/api/projetos/"+pr.ID+"/membros", `{"login":"bia"}`, ana); w.Code != 204 {
		t.Fatalf("dono adicionando: %d %s", w.Code, w.Body.String())
	}
	if w = request("POST", "/api/projetos/"+pr.ID+"/membros", `{"login":"ninguem"}`, ana); w.Code != 404 {
		t.Fatalf("login inexistente: %d", w.Code)
	}
	if w = request("DELETE", "/api/projetos/"+pr.ID+"/membros/"+strconv.FormatInt(anaUser.ID, 10), "", admin); w.Code != 409 {
		t.Fatalf("dono removido: %d", w.Code)
	}
	if w = request("DELETE", "/api/projetos/"+pr.ID, "", ana); w.Code != 204 {
		t.Fatalf("dono removendo projeto: %d %s", w.Code, w.Body.String())
	}

	// Projects without an owner predate ownership: anyone edits; only admins delete.
	legacy := &lab.Project{Name: "antigo", Repo: "https://gitlab.local/equipe/antigo.git", DefaultBranch: "main", DB: "mysql"}
	if err := l.NewProject(legacy); err != nil {
		t.Fatal(err)
	}
	legacySettings := `{"nome":"antigo","repo":"https://gitlab.local/equipe/antigo.git","branch_padrao":"main","banco":"mysql"}`
	if w = request("PUT", "/api/projetos/"+legacy.ID, legacySettings, bia); w.Code != 204 {
		t.Fatalf("projeto legado: %d %s", w.Code, w.Body.String())
	}
	if w = request("DELETE", "/api/projetos/"+legacy.ID, "", bia); w.Code != 403 {
		t.Fatalf("dev removendo projeto legado: %d", w.Code)
	}
}
