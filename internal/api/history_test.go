package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestHistoryAndBaselines(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.DB.Close() })
	project := &lab.Project{Name: "Projeto teste", Repo: "/tmp/repositorio", DefaultBranch: "main", DB: "mysql"}
	if err := l.NewProject(project); err != nil {
		t.Fatal(err)
	}
	env := &lab.Upload{ID: "20261101-000000-projeto", Project: project.Name, Repository: project.ID, Message: "versão inicial", CreatedAt: project.CreatedAt}
	if err := l.SaveUpload(env); err != nil {
		t.Fatal(err)
	}
	date := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	e := &lab.Run{ID: "20261101-000000-projeto", Upload: env.ID, Project: project.Name, Condition: "condicao-teste", Status: lab.StatusDone, CreatedAt: date, Branch: "main", Commit: "abc"}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	rel := &lab.Report{Scenarios: []*lab.ScenarioReport{{Name: "login", Capacity: 50, Levels: []*lab.LevelReport{{VUs: 50, P95: 120, ReqPerSec: 10, ErrorsPct: 1}}}}}
	b, err := json.Marshal(rel)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.DB.SaveReport(e.ID, b); err != nil {
		t.Fatal(err)
	}
	standalone := &lab.Upload{ID: "20261101-000001-avulso", Project: project.Name, CreatedAt: project.CreatedAt.Add(time.Second)}
	if err := l.SaveUpload(standalone); err != nil {
		t.Fatal(err)
	}
	unlinked := &lab.Run{ID: standalone.ID, Upload: standalone.ID, Project: project.Name, Condition: e.Condition, Status: lab.StatusDone, CreatedAt: standalone.CreatedAt}
	if err := l.Save(unlinked); err != nil {
		t.Fatal(err)
	}
	service := auth.New(l.DB.DB)
	login := func(name, role string) (*http.Cookie, auth.User) {
		t.Helper()
		u, err := service.CreateUser(name, name, "senha123", role)
		if err != nil {
			t.Fatal(err)
		}
		token, _, err := service.Login(name, "senha123", "127.0.0.1", "")
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: "lab_sessao", Value: token}, u
	}
	admin, adminUser := login("admin", "admin")
	dev, devUser := login("dev", "dev")
	if _, err := l.AddMember(project.ID, devUser.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.SetBaseline(project.ID, e.Condition, e.ID, adminUser.ID); err != nil {
		t.Fatal(err)
	}
	h := (&panel{lab: l, auth: service}).routes()
	call := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	base := "/api/projetos/" + project.ID
	refPath := base + "/referencias/" + e.Condition
	runBody := `{"execucao":"` + e.ID + `"}`
	w := call(http.MethodGet, base+"/historico?condicao="+e.Condition, "", dev)
	var history struct {
		Runs []struct {
			Run struct {
				ID      string `json:"id"`
				Message string `json:"mensagem"`
			} `json:"execucao"`
			Capacity map[string]int `json:"capacidade"`
			Report   *lab.Report    `json:"relatorio"`
		} `json:"execucoes"`
		Baseline string `json:"referencia"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &history) != nil {
		t.Fatalf("history: %d %s", w.Code, w.Body.String())
	}
	if len(history.Runs) != 1 || history.Baseline != e.ID || history.Runs[0].Run.ID != e.ID || history.Runs[0].Run.Message != env.Message || history.Runs[0].Capacity["login"] != 50 || history.Runs[0].Report.Scenarios[0].Levels[0].P95 != 120 {
		t.Fatalf("unexpected history: %s", w.Body.String())
	}
	w = call(http.MethodGet, base+"/condicoes", "", dev)
	var conditions struct {
		Conditions []struct {
			Condition string `json:"condicao"`
			Count     int    `json:"contagem"`
		} `json:"condicoes"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &conditions) != nil || len(conditions.Conditions) != 1 || conditions.Conditions[0].Condition != e.Condition || conditions.Conditions[0].Count != 1 {
		t.Fatalf("conditions: %d %s", w.Code, w.Body.String())
	}
	w = call(http.MethodGet, base+"/historico", "", dev)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing condition: %d", w.Code)
	}
	if w = call(http.MethodPut, refPath, runBody, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("PUT sem sessão: %d %s", w.Code, w.Body.String())
	}
	// Any member marks the reference; only administrators remove it.
	if w = call(http.MethodPut, refPath, runBody, dev); w.Code != http.StatusNoContent {
		t.Fatalf("PUT como membro: %d %s", w.Code, w.Body.String())
	}
	if w = call(http.MethodDelete, refPath, "", dev); w.Code != http.StatusForbidden {
		t.Fatalf("DELETE como membro não administrador: %d %s", w.Code, w.Body.String())
	}
	ref, err := l.ConditionBaseline(project.ID, e.Condition)
	if err != nil || ref != e.ID {
		t.Fatalf("baseline after denied writes: %q %v", ref, err)
	}
	w = call(http.MethodDelete, refPath, "", admin)
	if w.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
	w = call(http.MethodPut, refPath, `{"execucao":"20261101-000000-inexistente"}`, admin)
	if w.Code != http.StatusNotFound {
		t.Fatalf("invalid baseline: %d %s", w.Code, w.Body.String())
	}
	w = call(http.MethodPut, refPath, `{"execucao":"`+unlinked.ID+`"}`, admin)
	if w.Code != http.StatusNotFound {
		t.Fatalf("standalone baseline: %d %s", w.Code, w.Body.String())
	}
	ref, err = l.ConditionBaseline(project.ID, e.Condition)
	if err != nil || ref != "" {
		t.Fatalf("baseline after removal: %q %v", ref, err)
	}
	w = call(http.MethodPut, refPath, runBody, admin)
	if w.Code != http.StatusNoContent {
		t.Fatalf("set baseline: %d %s", w.Code, w.Body.String())
	}
	var setBy int64
	if err := l.DB.DB.QueryRow("SELECT definida_por FROM referencias WHERE projeto=? AND condicao=?", project.ID, e.Condition).Scan(&setBy); err != nil || setBy != adminUser.ID {
		t.Fatalf("baseline identity: %d %v", setBy, err)
	}
}

func TestRepeatValidatesRequest(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.DB.Close() })
	e := &lab.Run{ID: "20261101-000000-teste", Upload: "20261101-000000-envio", CreatedAt: time.Now()}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	p := &panel{lab: l}
	for _, body := range []string{`{"ref":"main","repeticoes":0}`, `{"ref":"main","repeticoes":4}`, `{"ref":""}`,
		`{"ref":"main","repeticoes":11,"ate":{"erro_fatal":true}}`, `{"ref":"main","ate":{}}`} {
		r := httptest.NewRequest("POST", "/", bytes.NewBufferString(body))
		r.SetPathValue("id", e.ID)
		w := httptest.NewRecorder()
		p.repeatRun(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"ref":"main"}`))
	r.SetPathValue("id", e.ID)
	w := httptest.NewRecorder()
	p.repeatRun(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("repetir execução sem vínculo: %d %s", w.Code, w.Body.String())
	}
}

func TestRepeatAnotherBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	origin := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = origin
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Teste", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=Teste", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(origin, "lab-carga"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origin, "lab-carga", "login.js"), []byte("export default function() {}"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origin, "composer.json"), []byte(`{"require":{"php":"^8.2","laravel/framework":"^11.0"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origin, "artisan"), []byte("#!/usr/bin/env php\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-q", "-m", "inicial")
	git("branch", "outra")
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.DB.Close() })
	if _, err := l.DB.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,criado_em,atualizado_em) VALUES(42,'outra','Outra pessoa','hash','dev','2026','2026')`); err != nil {
		t.Fatal(err)
	}
	project := &lab.Project{Name: "Teste", Repo: origin, DefaultBranch: "main", DB: "mysql"}
	if err := l.NewProject(project); err != nil {
		t.Fatal(err)
	}
	upload, err := l.CreateRefUpload(context.Background(), project.ID, "main", "Dev")
	if err != nil {
		t.Fatal(err)
	}
	base, err := l.NewRun(upload, lab.DefaultParams(upload), "Dev", 0)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"ref":"outra","repeticoes":2}`))
	r.SetPathValue("id", base.ID)
	r = r.WithContext(context.WithValue(r.Context(), userKey{}, auth.User{ID: 42, Name: "Outra pessoa"}))
	w := httptest.NewRecorder()
	(&panel{lab: l}).repeatRun(w, r)
	var response struct {
		Runs []lab.Run `json:"execucoes"`
	}
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Runs) != 2 {
		t.Fatalf("repeat: %d %s", w.Code, w.Body.String())
	}
	for _, e := range response.Runs {
		if e.Branch != "outra" || e.Commit != base.Commit || e.Condition != base.Condition || e.Status != lab.StatusQueued || e.Upload != upload.ID || e.Requester != "Outra pessoa" || e.UserID != 42 {
			t.Errorf("repeated run: %+v", e)
		}
	}
	r = httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"ref":"outra","repeticoes":5,"ate":{"erro_fatal":true,"max_ms":30000}}`))
	r.SetPathValue("id", base.ID)
	r = r.WithContext(context.WithValue(r.Context(), userKey{}, auth.User{ID: 42, Name: "Outra pessoa"}))
	w = httptest.NewRecorder()
	(&panel{lab: l}).repeatRun(w, r)
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Runs) != 1 {
		t.Fatalf("série deve enfileirar só a primeira tentativa: %d %s", w.Code, w.Body.String())
	}
	series := response.Runs[0].Repeat
	if series == nil || series.Max != 5 || series.Attempt != 1 || series.First != response.Runs[0].ID || !series.Until.Fatal || series.Until.MaxMs != 30000 {
		t.Fatalf("protocolo da série não foi preservado: %+v", series)
	}
}
