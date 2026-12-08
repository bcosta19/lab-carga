package feedback

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubCredentialsStayOnOriginalEndpoint(t *testing.T) {
	const token = "credential-value"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/equipe/lab/labels":
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("missing API authorization")
			}
		case "/login/oauth/access_token":
			if r.FormValue("refresh_token") != token {
				t.Error("missing OAuth form credential")
			}
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Location", "/unexpected")
		w.WriteHeader(http.StatusTemporaryRedirect)
		fmt.Fprint(w, token)
	}))
	defer server.Close()
	ctx := context.Background()
	gh := &GitHub{Token: token, Repo: "equipe/lab", baseURL: server.URL}
	if err := gh.EnsureLabel(ctx, "bug", "ffffff", ""); !isStatus(err, http.StatusTemporaryRedirect) || strings.Contains(err.Error(), token) {
		t.Fatalf("API error = %v", err)
	}
	s := &Service{oauthBase: server.URL}
	if _, err := s.oauthToken(ctx, url.Values{"refresh_token": {token}}); err == nil || !strings.Contains(err.Error(), "307") || strings.Contains(err.Error(), token) {
		t.Fatalf("OAuth error = %v", err)
	}
}

func TestGitHubRejectsInvalidRepositoryBeforeSending(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid repository sent an HTTP request: %s", r.URL)
	}))
	defer s.Close()
	ctx := context.Background()
	for _, repo := range []string{"equipe/..", "equipe/lab?ref=main", "equipe/lab#branch", "equipe/lab%2Foutro"} {
		gh := &GitHub{Token: "token", Repo: repo, baseURL: s.URL}
		if err := gh.EnsureLabel(ctx, "bug", "ffffff", ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid repository %q: %v", repo, err)
		}
	}
}

func TestUploadAttachmentConfirmsExistingIdenticalFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		sha  string
		ok   bool
	}{
		{name: "same content", sha: "ce013625030ba8dba906f756967f9e9ca394464a", ok: true},
		{name: "different content", sha: strings.Repeat("0", 40)},
		{name: "missing content"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const path = "relatos/1-aabbcc/imagem-1.png"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/repos/equipe/lab/branches/"+AttachmentBranch:
					w.WriteHeader(http.StatusOK)
				case r.URL.Path == "/repos/equipe/lab/contents/"+path && r.Method == http.MethodPut:
					w.WriteHeader(http.StatusUnprocessableEntity)
				case r.URL.Path == "/repos/equipe/lab/contents/"+path && r.Method == http.MethodGet:
					if r.URL.Query().Get("ref") != AttachmentBranch || r.Header.Get("Accept") != "application/vnd.github.object+json" {
						t.Error("attachment existence check must use the attachment branch and contents metadata")
					}
					if tc.sha == "" {
						http.NotFound(w, r)
						return
					}
					fmt.Fprintf(w, `{"type":"file","size":6,"sha":%q}`, tc.sha)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			gh := &GitHub{Token: "token", Repo: "equipe/lab", baseURL: server.URL}
			link, err := gh.UploadAttachment(context.Background(), path, []byte("hello\n"))
			if tc.ok {
				if err != nil || !strings.HasSuffix(link, path+"?raw=true") {
					t.Fatalf("confirmed previous upload: %q, %v", link, err)
				}
			} else if link != "" || !isStatus(err, http.StatusUnprocessableEntity) {
				t.Fatalf("unconfirmed upload accepted: %q, %v", link, err)
			}
		})
	}
}

func TestStoredAttachmentMustBeARegularGeneratedImage(t *testing.T) {
	s := &Service{dir: t.TempDir()}
	dir := filepath.Join(s.dir, "1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "imagem-1.png")
	if err := os.WriteFile(good, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(good, filepath.Join(dir, "imagem-2.png")); err != nil {
		t.Fatal(err)
	}
	r := Report{ID: 1, Attachments: []string{"imagem-1.png", "imagem-2.png", "subdir/imagem-1.png", "imagem-3.html"}}
	if got := s.AttachmentPath(r, r.Attachments[0]); got != good {
		t.Fatalf("regular generated attachment = %q", got)
	}
	for _, name := range r.Attachments[1:] {
		if got := s.AttachmentPath(r, name); got != "" {
			t.Errorf("unsafe stored attachment %q: %q", name, got)
		}
	}
	if err := s.send(context.Background(), nil, Report{ID: 1, Attachments: []string{"imagem-2.png"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsafe stored attachment reached GitHub: %v", err)
	}
}
