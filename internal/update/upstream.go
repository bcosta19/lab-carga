package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	upstreamRepo    = "bcosta19/lab-carga"
	upstreamAPIPath = "/repos/" + upstreamRepo
	upstreamWebPath = "/" + upstreamRepo
	upstreamAPI     = "https://api.github.com" + upstreamAPIPath
	upstreamWeb     = "https://github.com" + upstreamWebPath
	upstreamAPIDir  = upstreamAPIPath + "/releases/assets/"
	upstreamWebDir  = upstreamWebPath + "/releases/download/"
	maxMetadata     = 4 << 20
)

var errUpstreamRedirect = errors.New("redirecionamento do GitHub não permitido")

func newUpstreamClient() *http.Client {
	return &http.Client{
		Timeout: 15 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Metadata must stay at the canonical API path. Only release downloads may
			// redirect, and only to GitHub's HTTPS release asset storage.
			if len(via) > 4 || !canonicalAssetRequest(via[0].URL) || !trustedAssetRedirect(req.URL) {
				return errUpstreamRedirect
			}
			req.Header.Del("Authorization")
			req.Header.Del("X-GitHub-Api-Version")
			req.Header.Del("Referer")
			return nil
		},
	}
}

func canonicalAssetRequest(u *url.URL) bool {
	return u.Scheme == "https" &&
		(u.Host == "api.github.com" && strings.HasPrefix(u.Path, upstreamAPIDir) ||
			u.Host == "github.com" && strings.HasPrefix(u.Path, upstreamWebDir))
}

func trustedAssetRedirect(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawPath != "" || path.Clean(u.Path) != u.Path {
		return false
	}
	switch u.Host {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return strings.HasPrefix(u.Path, "/github-production-release-asset/") ||
			strings.HasPrefix(u.Path, "/github-production-release-asset-2e65be/")
	default:
		return false
	}
}

// token prefers LAB_UPDATE_GITHUB_TOKEN; otherwise it reuses the Relatos
// connection, which 0.7.0 used for updates, when it reads the official repo.
func (s *Service) token(ctx context.Context) string {
	if s.upstreamToken != "" || s.GitHubToken == nil {
		return s.upstreamToken
	}
	token, err := s.GitHubToken(ctx, upstreamRepo)
	if err != nil {
		return ""
	}
	return token
}

func (s *Service) upstreamResponse(ctx context.Context, target, accept, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	if req.URL.Scheme == "https" && req.URL.Host == "api.github.com" && strings.HasPrefix(req.URL.Path, upstreamAPIPath+"/") {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	res, err := s.upstream.Do(req)
	if err != nil {
		// Even the inner transport error can contain the signed URL (e.g. a malformed
		// Location header). Don't expose it in the panel or logs.
		switch {
		case errors.Is(err, errUpstreamRedirect):
			return nil, errUpstreamRedirect
		case errors.Is(err, context.Canceled):
			return nil, context.Canceled
		case errors.Is(err, context.DeadlineExceeded):
			return nil, context.DeadlineExceeded
		default:
			return nil, errors.New("não foi possível acessar o GitHub")
		}
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		if req.URL.Host == "api.github.com" && (res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusUnauthorized) {
			return nil, fmt.Errorf("GitHub respondeu %d; o repositório é privado: conecte o GitHub na página Relatos com o repositório %s ou configure LAB_UPDATE_GITHUB_TOKEN com leitura em Contents", res.StatusCode, upstreamRepo)
		}
		return nil, fmt.Errorf("GitHub respondeu %d", res.StatusCode)
	}
	return res, nil
}

func (s *Service) upstreamJSON(ctx context.Context, endpoint string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := s.upstreamResponse(ctx, upstreamAPI+endpoint, "application/vnd.github+json", s.token(ctx))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxMetadata+1))
	if err != nil {
		return err
	}
	if len(b) > maxMetadata {
		return errors.New("metadados do GitHub maiores que o limite")
	}
	return json.Unmarshal(b, out)
}

// downloadAsset uses the octet-stream API for private releases. Anonymous
// requests use the public download URL because the API may return JSON instead.
func (s *Service) downloadAsset(ctx context.Context, tag string, asset *Asset, dst io.Writer, limit int64) error {
	if asset.Size <= 0 || asset.Size > limit {
		return fmt.Errorf("tamanho do arquivo fora do limite de %d bytes", limit)
	}
	token := s.token(ctx)
	var target string
	if token != "" {
		target = "https://api.github.com" + upstreamAPIDir + strconv.FormatInt(asset.ID, 10)
	} else {
		target = "https://github.com" + upstreamWebDir + url.PathEscape(tag) + "/" + url.PathEscape(asset.Name)
	}
	res, err := s.upstreamResponse(ctx, target, "application/octet-stream", token)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.ContentLength >= 0 && res.ContentLength != asset.Size {
		return errors.New("tamanho do arquivo não confere com os metadados da release")
	}
	n, err := io.Copy(dst, io.LimitReader(res.Body, asset.Size+1))
	if err != nil {
		return err
	}
	if n != asset.Size {
		return errors.New("tamanho do arquivo não confere com os metadados da release")
	}
	return nil
}
