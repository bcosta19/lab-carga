package feedback

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// A maintainer connects GitHub in the panel through a GitHub App's device flow: the user
// access token lasts 8 hours and the refresh token 6 months, renewed on every refresh. The
// panel refreshes well before expiry, so the connection stays alive while the panel runs.

var (
	ErrNotConfigured = errors.New("integração com o GitHub não configurada")
	ErrNoConnect     = errors.New("nenhuma conexão em andamento; comece de novo")
)

// refreshMargin: tokens closer than this to expiring are renewed.
const refreshMargin = 30 * time.Minute

// Connection is the GitHub link as shown to maintainers; tokens never leave the server.
type Connection struct {
	Source         string `json:"origem"` // "painel", "ambiente" or ""
	Repo           string `json:"repositorio"`
	ClientID       string `json:"client_id"`
	Login          string `json:"login_github"`
	ConnectedBy    string `json:"conectado_por"`
	ExpiresAt      string `json:"expira_em"`
	RefreshExpires string `json:"renovacao_expira_em"`
	Error          string `json:"erro"`
}

// DeviceCode is what the maintainer needs to authorize the panel on github.com.
type DeviceCode struct {
	UserCode        string `json:"codigo"`
	VerificationURI string `json:"endereco"`
	Interval        int    `json:"intervalo"`
	ExpiresIn       int    `json:"expira_em_segundos"`
}

type pendingConnect struct {
	userID     int64
	clientID   string
	repo       string
	deviceCode string
	expires    time.Time
}

type stored struct {
	clientID, repo, login, token, refresh string
	expires, refreshExpires               time.Time
}

func (s *Service) loadStored() (stored, bool, error) {
	var st stored
	var exp, rexp string
	err := s.db.QueryRow("SELECT client_id,repositorio,login_github,token,expira_em,refresh_token,refresh_expira_em FROM integracao_github WHERE id=1").
		Scan(&st.clientID, &st.repo, &st.login, &st.token, &exp, &st.refresh, &rexp)
	if errors.Is(err, sql.ErrNoRows) {
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	st.expires, _ = time.Parse(time.RFC3339, exp)
	st.refreshExpires, _ = time.Parse(time.RFC3339, rexp)
	return st, true, nil
}

// Status describes the active connection: the panel one wins over the environment token.
func (s *Service) Status() (Connection, error) {
	var c Connection
	var by sql.NullString
	err := s.db.QueryRow("SELECT i.client_id,i.repositorio,i.login_github,i.expira_em,i.refresh_expira_em,i.erro,u.nome FROM integracao_github i LEFT JOIN usuarios u ON u.id=i.usuario_id WHERE i.id=1").
		Scan(&c.ClientID, &c.Repo, &c.Login, &c.ExpiresAt, &c.RefreshExpires, &c.Error, &by)
	if err == nil {
		c.Source, c.ConnectedBy = "painel", by.String
		return c, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return c, err
	}
	if s.env != nil {
		c.Source, c.Repo = "ambiente", s.env.Repo
	}
	return c, nil
}

// Configured reports whether issues can be opened on GitHub.
func (s *Service) Configured() bool {
	c, err := s.Status()
	return err == nil && c.Source != ""
}

// TokenFor returns the connection token (panel or environment) when it points at
// repo, so the updater can read releases of a private repository; "" otherwise.
func (s *Service) TokenFor(ctx context.Context, repo string) (string, error) {
	gh, err := s.client(ctx)
	if errors.Is(err, ErrNotConfigured) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(gh.Repo, repo) {
		return "", nil
	}
	return gh.Token, nil
}

// client returns a GitHub client with a valid token, refreshing the panel connection if needed.
func (s *Service) client(ctx context.Context) (*GitHub, error) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	st, ok, err := s.loadStored()
	if err != nil {
		return nil, err
	}
	if !ok {
		if s.env == nil {
			return nil, ErrNotConfigured
		}
		return s.env, nil
	}
	if !validRepo(st.repo) {
		return nil, fmt.Errorf("%w: informe o repositório como dono/nome", ErrInvalid)
	}
	if s.now().Add(refreshMargin).After(st.expires) {
		if st, err = s.refresh(ctx, st); err != nil {
			s.db.Exec("UPDATE integracao_github SET erro=? WHERE id=1", "renovação do token falhou: "+err.Error()+"; reconecte o GitHub")
			return nil, err
		}
	}
	return &GitHub{Token: st.token, Repo: st.repo, baseURL: s.apiBase}, nil
}

func (s *Service) refresh(ctx context.Context, st stored) (stored, error) {
	t, err := s.oauthToken(ctx, url.Values{"client_id": {st.clientID}, "grant_type": {"refresh_token"}, "refresh_token": {st.refresh}})
	if err != nil {
		return st, err
	}
	st.token, st.refresh = t.AccessToken, t.RefreshToken
	st.expires, st.refreshExpires = t.expiry(s.now())
	_, err = s.db.Exec("UPDATE integracao_github SET token=?, refresh_token=?, expira_em=?, refresh_expira_em=?, erro='', atualizado_em=? WHERE id=1",
		st.token, st.refresh, formatTime(st.expires), formatTime(st.refreshExpires), formatTime(s.now()))
	return st, err
}

type oauthResponse struct {
	AccessToken      string `json:"access_token"`
	ExpiresIn        int    `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresIn int    `json:"refresh_token_expires_in"`
	Error            string `json:"error"`
}

func (t oauthResponse) expiry(now time.Time) (time.Time, time.Time) {
	return now.Add(time.Duration(t.ExpiresIn) * time.Second), now.Add(time.Duration(t.RefreshExpiresIn) * time.Second)
}

var oauthClient = &http.Client{Timeout: 30 * time.Second, CheckRedirect: refuseRedirect}

func (s *Service) oauthPost(ctx context.Context, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.oauthBase+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := oauthClient.Do(req)
	if err != nil {
		return credentialTransportError(ctx)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("GitHub respondeu %d em %s", res.StatusCode, path)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(out)
}

// oauthToken exchanges a device code or refresh token; OAuth errors become Go errors.
func (s *Service) oauthToken(ctx context.Context, form url.Values) (oauthResponse, error) {
	var t oauthResponse
	if err := s.oauthPost(ctx, "/login/oauth/access_token", form, &t); err != nil {
		return t, err
	}
	if t.Error != "" {
		return t, oauthError(t.Error)
	}
	if t.AccessToken == "" || t.RefreshToken == "" || t.ExpiresIn <= 0 || t.RefreshExpiresIn <= 0 {
		return t, errors.New("o GitHub não devolveu um token renovável: ative a expiração de tokens (User-to-server token expiration) no GitHub App")
	}
	return t, nil
}

type oauthError string

func (e oauthError) Error() string {
	switch e {
	case "bad_refresh_token":
		return "token de renovação inválido no GitHub"
	case "incorrect_client_credentials":
		return "Client ID inválido no GitHub"
	default:
		return "o GitHub não autorizou a conexão"
	}
}

// StartConnect begins the device flow for a maintainer.
func (s *Service) StartConnect(ctx context.Context, userID int64, clientID, repo string) (DeviceCode, error) {
	clientID, repo = strings.TrimSpace(clientID), strings.Trim(strings.TrimSpace(repo), "/")
	if clientID == "" || !validRepo(repo) {
		return DeviceCode{}, fmt.Errorf("%w: informe o Client ID do GitHub App e o repositório como dono/nome", ErrInvalid)
	}
	s.connectMu.Lock()
	s.connectAttempt++
	attempt := s.connectAttempt
	s.pending = nil
	s.connectMu.Unlock()

	var out struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
		Error           string `json:"error"`
	}
	if err := s.oauthPost(ctx, "/login/device/code", url.Values{"client_id": {clientID}}, &out); err != nil {
		return DeviceCode{}, err
	}
	if out.Error != "" {
		if out.Error == "device_flow_disabled" {
			return DeviceCode{}, errors.New("ative \"Enable Device Flow\" nas configurações do GitHub App")
		}
		return DeviceCode{}, oauthError(out.Error)
	}
	if out.VerificationURI != "https://github.com/login/device" || out.DeviceCode == "" || out.UserCode == "" || out.ExpiresIn <= 0 || out.Interval <= 0 {
		return DeviceCode{}, errors.New("o GitHub devolveu um código de dispositivo inválido")
	}
	s.connectMu.Lock()
	defer s.connectMu.Unlock()
	if attempt != s.connectAttempt {
		return DeviceCode{}, ErrNoConnect
	}
	s.pending = &pendingConnect{userID: userID, clientID: clientID, repo: repo, deviceCode: out.DeviceCode, expires: s.now().Add(time.Duration(out.ExpiresIn) * time.Second)}
	return DeviceCode{UserCode: out.UserCode, VerificationURI: out.VerificationURI, Interval: out.Interval, ExpiresIn: out.ExpiresIn}, nil
}

// PollConnect checks once whether the maintainer authorized the panel.
// Returns "pendente" while waiting and "conectado" when saved.
func (s *Service) PollConnect(ctx context.Context) (string, error) {
	s.connectMu.Lock()
	p := s.pending
	s.connectMu.Unlock()
	if p == nil || s.now().After(p.expires) {
		return "", ErrNoConnect
	}
	t, err := s.oauthToken(ctx, url.Values{"client_id": {p.clientID}, "device_code": {p.deviceCode}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}})
	var oe oauthError
	if errors.As(err, &oe) {
		switch oe {
		case "authorization_pending", "slow_down":
			return "pendente", nil
		case "access_denied":
			return "", errors.New("autorização recusada no GitHub")
		case "expired_token":
			return "", ErrNoConnect
		}
	}
	if err != nil {
		return "", err
	}
	gh := &GitHub{Token: t.AccessToken, Repo: p.repo, baseURL: s.apiBase}
	var user struct {
		Login string `json:"login"`
	}
	if err = gh.get(ctx, "/user", &user); err != nil {
		return "", err
	}
	var repo struct {
		Permissions struct {
			Push bool `json:"push"`
		} `json:"permissions"`
	}
	if err = gh.do(ctx, http.MethodGet, "", nil, &repo); err != nil {
		if isStatus(err, http.StatusNotFound) {
			return "", fmt.Errorf("o GitHub App não tem acesso a %s: instale o app nesse repositório", p.repo)
		}
		return "", err
	}
	if !repo.Permissions.Push {
		return "", fmt.Errorf("a conta %s não tem permissão de escrita em %s", user.Login, p.repo)
	}
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	s.connectMu.Lock()
	defer s.connectMu.Unlock()
	if s.pending != p || !s.now().Before(p.expires) {
		return "", ErrNoConnect
	}
	exp, rexp := t.expiry(s.now())
	now := formatTime(s.now())
	_, err = s.db.Exec(`INSERT INTO integracao_github(id,usuario_id,client_id,repositorio,login_github,token,expira_em,refresh_token,refresh_expira_em,erro,atualizado_em) VALUES(1,?,?,?,?,?,?,?,?,'',?)
		ON CONFLICT(id) DO UPDATE SET usuario_id=excluded.usuario_id, client_id=excluded.client_id, repositorio=excluded.repositorio, login_github=excluded.login_github, token=excluded.token, expira_em=excluded.expira_em, refresh_token=excluded.refresh_token, refresh_expira_em=excluded.refresh_expira_em, erro='', atualizado_em=excluded.atualizado_em`,
		p.userID, p.clientID, p.repo, user.Login, t.AccessToken, formatTime(exp), t.RefreshToken, formatTime(rexp), now)
	if err != nil {
		return "", err
	}
	s.pending = nil
	s.labelsReady.Store(false)
	s.Wake()
	return "conectado", nil
}

// Disconnect forgets the panel connection; the environment token, if any, takes over.
func (s *Service) Disconnect() error {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	s.connectMu.Lock()
	defer s.connectMu.Unlock()
	if _, err := s.db.Exec("DELETE FROM integracao_github WHERE id=1"); err != nil {
		return err
	}
	s.connectAttempt++
	s.pending = nil
	s.labelsReady.Store(false)
	return nil
}
