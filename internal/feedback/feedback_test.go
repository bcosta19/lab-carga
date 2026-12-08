package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bcosta19/lab-carga/internal/database"
	"github.com/bcosta19/lab-carga/internal/notify"
)

var png = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00")

type fakeGitHub struct {
	mu        sync.Mutex
	calls     []string
	issue     map[string]any
	failIssue bool
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/repos/equipe/lab")
	f.calls = append(f.calls, r.Method+" "+path)
	switch {
	case r.Method == "GET" && strings.HasPrefix(path, "/branches/"):
		http.NotFound(w, r)
	case path == "/git/trees" || path == "/git/commits":
		w.Write([]byte(`{"sha":"abc"}`))
	case r.Method == "GET" && path == "/issues":
		w.Write([]byte(`[{"number":42,"state":"closed","comments":2,"html_url":"https://github.com/equipe/lab/issues/42"}]`))
	case path == "/issues":
		if f.failIssue {
			http.Error(w, `{"message":"indisponível"}`, http.StatusBadGateway)
			return
		}
		json.NewDecoder(r.Body).Decode(&f.issue)
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"number":42,"html_url":"https://github.com/equipe/lab/issues/42"}`))
	case path == "/labels":
		w.WriteHeader(http.StatusUnprocessableEntity) // already exists
	default:
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{}`))
	}
}

func testService(t *testing.T, gh http.Handler) *Service {
	t.Helper()
	b, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	if _, err = b.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,criado_em,atualizado_em) VALUES(1,'ana','Ana','x','dev','2026','2026')`); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	return New(b.DB, t.TempDir(), &GitHub{Token: "t", Repo: "equipe/lab", baseURL: srv.URL})
}

func TestReportBecomesIssueWithLabelsAndImage(t *testing.T) {
	gh := &fakeGitHub{failIssue: true}
	s := testService(t, gh)
	if _, err := s.Create(1, "Ana (ana)", "melhoria", "x", "y", nil, []Attachment{{Data: []byte("not an image")}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-image accepted: %v", err)
	}
	if _, err := s.Create(1, "Ana (ana)", "melhoria", "x", "y", []string{"inventada"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown tag accepted: %v", err)
	}
	r, err := s.Create(1, "Ana (ana)", "melhoria", "Comparar três commits", "Hoje só comparo dois.", []string{"relatorios", "painel", "painel"}, []Attachment{{Data: png}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Tags, []string{"relatorios", "painel"}) || !slices.Equal(r.Attachments, []string{"imagem-1.png"}) {
		t.Fatalf("stored: %+v", r)
	}
	s.SendPending(context.Background())
	if r, _ = s.Get(r.ID); r.SentAt != "" || !strings.Contains(r.Error, "502") {
		t.Fatalf("failure must be kept for retry: %+v", r)
	}
	gh.failIssue = false
	s.SendPending(context.Background())
	if r, _ = s.Get(r.ID); r.IssueNumber != 42 || r.SentAt == "" || r.Error != "" {
		t.Fatalf("not sent: %+v", r)
	}
	labels := gh.issue["labels"].([]any)
	if len(labels) != 4 || labels[0] != "enhancement" || labels[1] != "via painel" || labels[2] != "área: relatórios" {
		t.Fatalf("labels: %v", labels)
	}
	body := gh.issue["body"].(string)
	path := attachmentRepoPath(r.ID, "imagem-1.png", png)
	if path == attachmentRepoPath(r.ID, "imagem-1.png", append(png[:len(png):len(png)], 1)) {
		t.Fatalf("another image of a reused report id must not share the path %s", path)
	}
	for _, want := range []string{"### Tipo\n\nProposta de melhoria", "Hoje só comparo dois.", "- Relatórios", "![imagem-1.png](https://github.com/equipe/lab/blob/anexos-relatos/" + path + "?raw=true)", "Ana (ana)"} {
		if !strings.Contains(body, want) {
			t.Errorf("body without %q:\n%s", want, body)
		}
	}
	if !slices.Contains(gh.calls, "POST /git/refs") || !slices.Contains(gh.calls, "PUT /contents/"+path) {
		t.Fatalf("attachment branch/upload: %v", gh.calls)
	}
	n := len(gh.calls)
	s.SendPending(context.Background())
	if len(gh.calls) != n {
		t.Fatal("sent reports must not be sent again")
	}
}

func TestListVisibility(t *testing.T) {
	s := testService(t, &fakeGitHub{})
	if _, err := s.db.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,criado_em,atualizado_em) VALUES(2,'bia','Bia','x','dev','2026','2026')`); err != nil {
		t.Fatal(err)
	}
	for _, user := range []int64{1, 2} {
		if _, err := s.Create(user, "x", "problema", "t", "d", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	own, _ := s.List(1, false)
	all, _ := s.List(1, true)
	if len(own) != 1 || own[0].UserID != 1 || len(all) != 2 {
		t.Fatalf("own %d all %d", len(own), len(all))
	}
}

func TestWatchIssuesNotifiesAuthorOnce(t *testing.T) {
	gh := &fakeGitHub{}
	s := testService(t, gh)
	s.Notify = notify.New(s.db)
	if _, err := s.Create(1, "Ana (ana)", "problema", "Tela lenta", "d", nil, nil); err != nil {
		t.Fatal(err)
	}
	s.SendPending(context.Background())
	s.watchIssues(context.Background())
	s.watchIssues(context.Background()) // closed issues are no longer tracked
	list, _, _ := s.Notify.List(1, 30)
	kinds := []string{}
	for _, n := range list {
		kinds = append(kinds, n.Kind)
	}
	if !slices.Equal(kinds, []string{notify.KindIssueClosed, notify.KindIssueComment}) {
		t.Fatalf("notifications: %v", kinds)
	}
}
