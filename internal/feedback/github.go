package feedback

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// AttachmentBranch keeps report images out of main: an orphan branch only for attachments.
const AttachmentBranch = "anexos-relatos"

// GitHub is the minimal REST client that turns reports into issues.
type GitHub struct {
	Token   string
	Repo    string // owner/name
	baseURL string // https://api.github.com; overridden in tests
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)

func validRepo(repo string) bool {
	_, name, _ := strings.Cut(repo, "/")
	return repoPattern.MatchString(repo) && name != "." && name != ".."
}

// GitHubFromEnv reads LAB_GITHUB_TOKEN and LAB_GITHUB_REPO; nil when not configured.
func GitHubFromEnv() *GitHub {
	token := strings.TrimSpace(os.Getenv("LAB_GITHUB_TOKEN"))
	repo := strings.TrimSpace(os.Getenv("LAB_GITHUB_REPO"))
	if token == "" || !validRepo(repo) {
		return nil
	}
	return &GitHub{Token: token, Repo: repo}
}

// Keep credential-bearing requests at the original endpoint, including POST bodies.
func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

var apiClient = &http.Client{Timeout: 60 * time.Second, CheckRedirect: refuseRedirect}

func credentialTransportError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("não foi possível acessar o GitHub")
}

// apiError carries the status without propagating remote response bodies to logs or the panel.
type apiError struct{ Status int }

func (e *apiError) Error() string {
	return fmt.Sprintf("GitHub respondeu %d", e.Status)
}

// do calls an endpoint under /repos/{owner}/{name}.
func (g *GitHub) do(ctx context.Context, method, path string, in, out any) error {
	if !validRepo(g.Repo) {
		return fmt.Errorf("%w: informe o repositório como dono/nome", ErrInvalid)
	}
	return g.request(ctx, method, "/repos/"+g.Repo+path, "application/vnd.github+json", in, out)
}

// get calls an endpoint outside the repository, such as /user.
func (g *GitHub) get(ctx context.Context, path string, out any) error {
	return g.request(ctx, http.MethodGet, path, "application/vnd.github+json", nil, out)
}

func (g *GitHub) request(ctx context.Context, method, path, accept string, in, out any) error {
	base := g.baseURL
	if base == "" {
		base = "https://api.github.com"
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := apiClient.Do(req)
	if err != nil {
		return credentialTransportError(ctx)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return &apiError{Status: res.StatusCode}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
}

func isStatus(err error, status int) bool {
	e, ok := err.(*apiError)
	return ok && e.Status == status
}

// EnsureLabel creates the label; 422 means it already exists, which is fine.
func (g *GitHub) EnsureLabel(ctx context.Context, name, color, description string) error {
	err := g.do(ctx, http.MethodPost, "/labels", map[string]string{"name": name, "color": color, "description": description}, nil)
	if isStatus(err, http.StatusUnprocessableEntity) {
		return nil
	}
	return err
}

// ensureBranch creates the orphan attachment branch on first use.
func (g *GitHub) ensureBranch(ctx context.Context) error {
	err := g.do(ctx, http.MethodGet, "/branches/"+AttachmentBranch, nil, nil)
	if !isStatus(err, http.StatusNotFound) {
		return err
	}
	var tree, commit struct {
		SHA string `json:"sha"`
	}
	readme := "Imagens anexadas aos relatos enviados pelo painel do lab-carga. Branch mantida automaticamente; não faça merge.\n"
	if err = g.do(ctx, http.MethodPost, "/git/trees", map[string]any{"tree": []map[string]string{{"path": "README.md", "mode": "100644", "type": "blob", "content": readme}}}, &tree); err != nil {
		return err
	}
	if err = g.do(ctx, http.MethodPost, "/git/commits", map[string]any{"message": "Anexos dos relatos do painel", "tree": tree.SHA, "parents": []string{}}, &commit); err != nil {
		return err
	}
	err = g.do(ctx, http.MethodPost, "/git/refs", map[string]string{"ref": "refs/heads/" + AttachmentBranch, "sha": commit.SHA}, nil)
	if isStatus(err, http.StatusUnprocessableEntity) && g.do(ctx, http.MethodGet, "/branches/"+AttachmentBranch, nil, nil) == nil {
		return nil // confirmed a concurrent creation
	}
	return err
}

// UploadAttachment stores the file on the attachment branch and returns a URL that renders in
// the issue for anyone with access to the (possibly private) repository.
func (g *GitHub) UploadAttachment(ctx context.Context, path string, data []byte) (string, error) {
	if err := g.ensureBranch(ctx); err != nil {
		return "", err
	}
	escaped := (&url.URL{Path: path}).EscapedPath()
	endpoint := "/contents/" + escaped
	err := g.do(ctx, http.MethodPut, endpoint, map[string]string{
		"message": "Anexo " + path,
		"content": base64.StdEncoding.EncodeToString(data),
		"branch":  AttachmentBranch,
	}, nil)
	if isStatus(err, http.StatusUnprocessableEntity) {
		// An earlier attempt may have uploaded the same file before the issue failed.
		// GitHub also uses 422 for validation failures, so check what is actually there.
		var existing struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
			Size int    `json:"size"`
		}
		if getErr := g.request(ctx, http.MethodGet, "/repos/"+g.Repo+endpoint+"?ref="+AttachmentBranch,
			"application/vnd.github.object+json", nil, &existing); getErr == nil &&
			existing.Type == "file" && existing.Size == len(data) && existing.SHA == gitBlobSHA(data) {
			err = nil
		}
	}
	if err != nil {
		return "", err
	}
	return "https://github.com/" + g.Repo + "/blob/" + AttachmentBranch + "/" + escaped + "?raw=true", nil
}

// gitBlobSHA is Git's object identifier, not an authentication check.
func gitBlobSHA(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return fmt.Sprintf("%x", h.Sum(nil))
}

// CreateIssue opens the issue and returns its number and page.
func (g *GitHub) CreateIssue(ctx context.Context, title, body string, labels []string) (int, string, error) {
	var out struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	err := g.do(ctx, http.MethodPost, "/issues", map[string]any{"title": title, "body": body, "labels": labels}, &out)
	return out.Number, out.HTMLURL, err
}
