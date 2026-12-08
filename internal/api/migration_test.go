package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestStateMigrationRoutes(t *testing.T) {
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
	restarted := make(chan struct{}, 1)
	h := (&panel{lab: l, auth: s, restart: func() { restarted <- struct{}{} }}).routes()
	request := func(method, path string, body []byte, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://lab.local"+path, bytes.NewReader(body))
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	for _, c := range []struct{ method, path string }{
		{"GET", "/api/servidor/estado"},
		{"GET", "/api/servidor/estado/exportar"},
		{"POST", "/api/servidor/estado/importar"},
		{"POST", "/api/servidor/estado/aplicar"},
		{"DELETE", "/api/servidor/estado/importar"},
	} {
		if w := request(c.method, c.path, nil, maintainer); w.Code != 403 {
			t.Fatalf("%s %s as maintainer without admin role: %d", c.method, c.path, w.Code)
		}
	}
	if w := request("POST", "/api/servidor/backup", nil, maintainer); w.Code != 403 {
		t.Fatalf("maintainer on admin-only route: %d", w.Code)
	}
	w := request("GET", "/api/servidor/estado", nil, admin)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"tamanhos"`) || !strings.Contains(w.Body.String(), `"pendente":null`) {
		t.Fatalf("status: %d %s", w.Code, w.Body.String())
	}
	if w := request("POST", "/api/servidor/estado/aplicar", nil, admin); w.Code != 409 {
		t.Fatalf("apply without staged import: %d", w.Code)
	}

	w = request("GET", "/api/servidor/estado/exportar?incluir_testes=0", nil, admin)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Disposition"), `attachment; filename="lab-carga-estado-`) || !bytes.HasPrefix(w.Body.Bytes(), []byte{0x1f, 0x8b}) {
		t.Fatalf("export: %d %v", w.Code, w.Header())
	}
	bundle := w.Body.Bytes()
	w = request("POST", "/api/servidor/estado/importar", bundle, admin)
	if w.Code != 201 {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	var staged struct {
		Users int `json:"usuarios"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &staged); err != nil || staged.Users != 2 {
		t.Fatalf("staged summary: %s %v", w.Body.String(), err)
	}
	if w := request("POST", "/api/servidor/estado/importar", []byte("lixo"), admin); w.Code != 422 {
		t.Fatalf("invalid bundle: %d %s", w.Code, w.Body.String())
	}
	if w := request("DELETE", "/api/servidor/estado/importar", nil, admin); w.Code != 204 {
		t.Fatalf("cancel unconfirmed import: %d", w.Code)
	}
	if w := request("POST", "/api/servidor/estado/importar", bundle, admin); w.Code != 201 {
		t.Fatalf("prepare after cancel: %d %s", w.Code, w.Body.String())
	}

	run := &lab.Run{ID: "20261101-000000-teste", Upload: "e", Project: "P", Status: lab.StatusQueued, CreatedAt: time.Now()}
	if err := l.Save(run); err != nil {
		t.Fatal(err)
	}
	if w := request("POST", "/api/servidor/estado/aplicar", nil, admin); w.Code != 409 {
		t.Fatalf("apply with persisted run not yet enqueued: %d %s", w.Code, w.Body.String())
	}
	l.Enqueue(run.ID)
	if w := request("GET", "/api/servidor/estado/exportar", nil, admin); w.Code != 409 || !strings.Contains(w.Body.String(), "fila") {
		t.Fatalf("export with queued run: %d %s", w.Code, w.Body.String())
	}
	if w := request("POST", "/api/servidor/estado/aplicar", nil, admin); w.Code != 409 || !strings.Contains(w.Body.String(), "fila") {
		t.Fatalf("apply with queued run: %d %s", w.Code, w.Body.String())
	}
	if w := request("POST", "/api/execucoes/"+run.ID+"/cancelar", nil, admin); w.Code != 204 {
		t.Fatalf("cancel run: %d", w.Code)
	}
	if draining, _ := l.DrainState(); draining {
		t.Fatal("refused apply left the queue drained")
	}
	if w := request("POST", "/api/servidor/estado/aplicar", nil, admin); w.Code != 202 {
		t.Fatalf("apply: %d %s", w.Code, w.Body.String())
	}
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("apply did not restart the panel")
	}
	if w := request("DELETE", "/api/servidor/estado/importar", nil, admin); w.Code != 503 {
		t.Fatalf("cancel confirmed import: %d", w.Code)
	}
	if w := request("POST", "/api/servidor/estado/importar", bundle, admin); w.Code != 503 {
		t.Fatalf("replace confirmed import: %d", w.Code)
	}
	if w := request("GET", "/api/servidor/estado", nil, admin); !strings.Contains(w.Body.String(), `"confirmado":true`) {
		t.Fatalf("confirmed import lost: %s", w.Body.String())
	}
}

func TestExportExcludesConcurrentMutations(t *testing.T) {
	p := &panel{}
	exportStarted := make(chan struct{})
	mutationStarted := make(chan struct{})
	allowExport := make(chan struct{})
	exportDone := make(chan struct{})
	mutationDone := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(allowExport)
		}
	}()
	h := p.migrationBarrier(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/servidor/estado/exportar" {
			close(exportStarted)
			<-allowExport
		} else {
			close(mutationStarted)
		}
		w.WriteHeader(http.StatusOK)
	}))
	go func() {
		defer close(exportDone)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/servidor/estado/exportar", nil))
	}()
	select {
	case <-exportStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("export did not begin")
	}
	go func() {
		defer close(mutationDone)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/projetos", nil))
	}()
	select {
	case <-mutationStarted:
		t.Fatal("mutation entered during export")
	case <-time.After(30 * time.Millisecond):
	}
	close(allowExport)
	released = true
	for _, done := range []<-chan struct{}{exportDone, mutationDone} {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("export did not release the mutation barrier")
		}
	}
}
