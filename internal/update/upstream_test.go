package update

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreparePrivateReleaseUsesDedicatedToken(t *testing.T) {
	t.Setenv("LAB_GITHUB_REPO", "other/repo")
	t.Setenv("LAB_GITHUB_TOKEN", "feedback-only")
	e := newEnvWithToken(t, "updater-contents-read")
	// A later environment change must not switch the client's credentials.
	t.Setenv("LAB_UPDATE_GITHUB_TOKEN", "changed-after-new")
	e.prepare(t)
	if len(e.gh.cdnAuth) != 2 || e.gh.cdnAuth[0] != "" || e.gh.cdnAuth[1] != "" {
		t.Fatalf("private asset redirects must not carry credentials: %v", e.gh.cdnAuth)
	}
}

// Without LAB_UPDATE_GITHUB_TOKEN, a private release is read with the Relatos
// connection, as in 0.7.0, only when it points at the official repository.
func TestPrivateReleaseFallsBackToRelatosConnection(t *testing.T) {
	e := newEnvWithToken(t, "relatos-token")
	e.svc.upstreamToken = ""
	connected := "bcosta19/lab-carga"
	e.svc.GitHubToken = func(_ context.Context, repo string) (string, error) {
		if !strings.EqualFold(repo, connected) {
			return "", nil
		}
		return "relatos-token", nil
	}
	e.prepare(t)

	connected = "outra/conta"
	_, err := e.svc.Latest(context.Background(), true)
	if err == nil || !strings.Contains(err.Error(), "página Relatos") {
		t.Fatalf("sem conexão do repositório oficial: %v", err)
	}
}

func TestReleaseMetadataCannotSupplyURLs(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/bcosta19/lab-carga/releases" || r.URL.Query().Get("per_page") != "30" {
			t.Errorf("unexpected release query: %s", r.URL)
		}
		fmt.Fprint(w, `[{"tag_name":"v1.2.3","html_url":"https://example.invalid/release","assets":[
			{"id":1,"name":"lab-carga-v1.2.3-linux-amd64.tar.gz","size":200,"browser_download_url":"https://example.invalid/archive"},
			{"id":2,"name":"checksums.txt","size":120,"url":"https://example.invalid/checksums"}]}]`)
	}))
	defer api.Close()
	s := New(t.TempDir(), "")
	s.arch = "amd64"
	s.upstream.Transport = localTransport(t, map[string]*httptest.Server{"api.github.com": api})
	r, err := s.Latest(context.Background(), false)
	if err != nil || r == nil || !r.HasBinary || r.URL != "https://github.com/bcosta19/lab-carga/releases/tag/v1.2.3" {
		t.Fatalf("release = %+v, %v", r, err)
	}
}

func TestLatestRejectsRedirect(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://release-assets.githubusercontent.com/github-production-release-asset/123", http.StatusFound)
	}))
	defer api.Close()
	s := New(t.TempDir(), "")
	s.upstream.Transport = localTransport(t, map[string]*httptest.Server{"api.github.com": api})
	if r, err := s.Latest(context.Background(), false); r != nil || err == nil || !strings.Contains(err.Error(), "redirecionamento") {
		t.Fatalf("redirect accepted: release = %+v, %v", r, err)
	}
}

func TestPrepareRejectsUntrustedAssetRedirects(t *testing.T) {
	const signed = "?sig=not-for-the-panel"
	for _, target := range []string{
		"https://example.invalid/github-production-release-asset/123" + signed,
		"http://release-assets.githubusercontent.com/github-production-release-asset/123" + signed,
		"https://release-assets.githubusercontent.com:8443/github-production-release-asset/123" + signed,
		"https://release-assets.githubusercontent.com.evil.invalid/github-production-release-asset/123" + signed,
		"https://user@release-assets.githubusercontent.com/github-production-release-asset/123" + signed,
		"https://objects.githubusercontent.com/not-a-release/123" + signed,
	} {
		t.Run(target, func(t *testing.T) {
			e := newEnv(t)
			e.release(t)
			e.gh.redirect = target
			err := e.svc.Prepare(context.Background(), "v1.2.3")
			if statusOf(err) != http.StatusBadGateway || !strings.Contains(err.Error(), "redirecionamento") || strings.Contains(err.Error(), signed) {
				t.Fatalf("unexpected rejection: %v", err)
			}
			if len(e.gh.cdnAuth) != 0 || e.svc.prepared("v1.2.3") != nil {
				t.Fatal("rejected transfer reached the CDN or was staged")
			}
		})
	}
}

func TestLatestRejectsAmbiguousAssetMetadata(t *testing.T) {
	for name, alter := range map[string]func([]Asset) []Asset{
		"duplicate name": func(a []Asset) []Asset { return append(a, a[0]) },
		"duplicate ID":   func(a []Asset) []Asset { a[0].ID = a[1].ID; return a },
		"missing ID":     func(a []Asset) []Asset { a[0].ID = 0; return a },
		"oversize":       func(a []Asset) []Asset { a[1].Size = maxChecksums + 1; return a },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.release(t)
			r := &e.gh.releases[0]
			r.Assets = alter(r.Assets)
			if err := e.svc.Prepare(context.Background(), "v1.2.3"); statusOf(err) != http.StatusBadGateway {
				t.Fatalf("invalid metadata accepted: %v", err)
			}
			if len(e.gh.cdnAuth) != 0 {
				t.Fatal("download began with invalid metadata")
			}
		})
	}
}

func TestApplyRequiresPreparationUnderPinnedSource(t *testing.T) {
	e := newEnv(t)
	e.release(t)
	const tag = "v1.2.3"
	dir := e.svc.tagDir(tag)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b := []byte("binario versao=1.2.3")
	if err := os.WriteFile(filepath.Join(dir, binaryName), b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(dir, "preparado.json"), preparedInfo{Tag: tag, Size: int64(len(b)), SHA256: sha(b)}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if st := e.svc.Status(ctx, false); st.Prepared || !st.Available {
		t.Fatalf("legacy stage advertised as prepared: %+v", st)
	}
	if err := e.svc.Apply(ctx, tag, ApplyNow, "ana"); statusOf(err) != http.StatusConflict {
		t.Fatalf("legacy stage accepted: %v", err)
	}
}

func TestChecksumRejectsDuplicateEntry(t *testing.T) {
	line := strings.Repeat("a", 64) + "  package.tar.gz\n"
	if _, err := checksumFor(line+line, "package.tar.gz"); statusOf(err) != http.StatusUnprocessableEntity {
		t.Fatalf("ambiguous checksum accepted: %v", err)
	}
}
