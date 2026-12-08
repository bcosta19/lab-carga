package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/notify"
)

type userKey struct{}
type demoKey struct{}

func sessionCookieName(r *http.Request) string {
	if r.Context().Value(demoKey{}) == true {
		return "lab_demo_sessao"
	}
	return "lab_sessao"
}

func requestUser(r *http.Request) auth.User {
	u, _ := r.Context().Value(userKey{}).(auth.User)
	return u
}

func sessionToken(r *http.Request) string {
	c, err := r.Cookie(sessionCookieName(r))
	if err != nil {
		return ""
	}
	return c.Value
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	c := &http.Cookie{Name: sessionCookieName(r), Value: token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 86400}
	if token == "" {
		c.MaxAge = -1
		c.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, c)
}

func (p *panel) protect(next http.Handler) http.Handler {
	csrf := http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.authorize(next, w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.lab != nil && p.lab.Demo {
			r = r.WithContext(context.WithValue(r.Context(), demoKey{}, true))
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			csrf.ServeHTTP(w, r)
			return
		}
		p.authorize(next, w, r)
	})
}

func (p *panel) authorize(next http.Handler, w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	public := path == "/api/demo" || (p.lab != nil && p.lab.Demo && path == "/api/demo/sessao") || path == "/api/auth/entrar" || path == "/api/auth/configurar" || path == "/api/auth/solicitar" || path == "/api/auth/eu" || path == "/api/saude" || strings.HasPrefix(path, "/api/interno/")
	file := path == "/modelo.zip" || (strings.HasPrefix(path, "/execucoes/") && (strings.HasSuffix(path, "/relatorio.html") || strings.HasSuffix(path, "/log") || strings.Contains(path, "/arquivos/")))
	if public || (!strings.HasPrefix(path, "/api/") && !file) {
		next.ServeHTTP(w, r)
		return
	}
	u, err := p.auth.Authenticate(sessionToken(r))
	if err != nil {
		respondError(w, http.StatusUnauthorized, "sessão necessária")
		return
	}
	setSessionCookie(w, r, sessionToken(r))
	adminOnly := strings.HasPrefix(path, "/api/usuarios") || strings.HasPrefix(path, "/api/backups") || strings.HasPrefix(path, "/api/diagnostico") || (strings.HasPrefix(path, "/api/servidor") && !isMaintainerPath(path)) || (r.Method == http.MethodDelete && strings.HasPrefix(path, "/api/projetos/") && strings.Contains(path, "/referencias/"))
	if adminOnly && u.Role != "admin" {
		respondError(w, http.StatusForbidden, "acesso restrito a administradores")
		return
	}
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
}

// The update handlers check the maintainer flag independently of the admin role.
// State migration is admin-only because it exports and replaces user identities.
func isMaintainerPath(path string) bool {
	const prefix = "/api/servidor/atualizacao"
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func authError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		respondError(w, http.StatusUnauthorized, "login ou senha inválidos")
	case errors.Is(err, auth.ErrRateLimited):
		respondError(w, http.StatusTooManyRequests, "login ou senha inválidos")
	case errors.Is(err, auth.ErrSetupClosed):
		respondError(w, http.StatusGone, "configuração inicial encerrada")
	case errors.Is(err, auth.ErrInvalidToken):
		respondError(w, http.StatusForbidden, "token inválido")
	case errors.Is(err, auth.ErrNotFound):
		respondError(w, http.StatusNotFound, "registro não encontrado")
	case errors.Is(err, auth.ErrLastAdmin):
		respondError(w, http.StatusConflict, err.Error())
	case errors.Is(err, auth.ErrLoginTaken):
		respondError(w, http.StatusConflict, err.Error())
	case errors.Is(err, auth.ErrPendingApproval):
		respondError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, auth.ErrTooManyRequests):
		respondError(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, auth.ErrNotConfigured):
		respondError(w, http.StatusConflict, err.Error())
	default:
		respondError(w, http.StatusUnprocessableEntity, err.Error())
	}
}

func clientIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

func (p *panel) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login    string `json:"login"`
		Password string `json:"senha"`
	}
	if !readBody(w, r, &req) {
		return
	}
	token, u, err := p.auth.Login(req.Login, req.Password, clientIP(r), r.UserAgent())
	if err != nil {
		authError(w, err)
		return
	}
	setSessionCookie(w, r, token)
	respondJSON(w, http.StatusOK, u)
}

func (p *panel) setup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Login    string `json:"login"`
		Name     string `json:"nome"`
		Password string `json:"senha"`
	}
	if !readBody(w, r, &req) {
		return
	}
	_, err := p.auth.Setup(req.Token, req.Login, req.Name, req.Password)
	if err != nil {
		authError(w, err)
		return
	}
	token, u, err := p.auth.Login(req.Login, req.Password, clientIP(r), r.UserAgent())
	if err != nil {
		authError(w, err)
		return
	}
	setSessionCookie(w, r, token)
	respondJSON(w, http.StatusCreated, u)
}

func (p *panel) requestAccess(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login    string `json:"login"`
		Name     string `json:"nome"`
		Password string `json:"senha"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if err := p.auth.RequestAccess(req.Login, req.Name, req.Password); err != nil {
		authError(w, err)
		return
	}
	if p.notify != nil {
		p.notify.SendToRole("admin", notify.KindAccessRequest, "Pedido de acesso: "+strings.TrimSpace(req.Name)+" ("+strings.TrimSpace(req.Login)+")", "/usuarios")
	}
	w.WriteHeader(http.StatusAccepted)
}

func (p *panel) me(w http.ResponseWriter, r *http.Request) {
	hasUsers, err := p.auth.HasUsers()
	if err != nil {
		respondError(w, http.StatusInternalServerError, "erro ao consultar usuários")
		return
	}
	u, err := p.auth.Authenticate(sessionToken(r))
	if err != nil {
		if p.lab.Demo {
			p.demoLogin(w, r, "ana")
			return
		}
		respondJSON(w, http.StatusUnauthorized, map[string]any{"configurar": !hasUsers})
		return
	}
	setSessionCookie(w, r, sessionToken(r))
	respondJSON(w, http.StatusOK, map[string]any{"usuario": u, "configurar": !hasUsers})
}

func (p *panel) logout(w http.ResponseWriter, r *http.Request) {
	if err := p.auth.Logout(sessionToken(r)); err != nil {
		authError(w, err)
		return
	}
	setSessionCookie(w, r, "")
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) changePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"atual"`
		New     string `json:"nova"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if err := p.auth.ChangePassword(requestUser(r).ID, sessionToken(r), req.Current, req.New); err != nil {
		authError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := p.auth.ListUsers()
	if err != nil {
		authError(w, err)
		return
	}
	if users == nil {
		users = []auth.User{}
	}
	respondJSON(w, http.StatusOK, users)
}

func (p *panel) createUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login    string `json:"login"`
		Name     string `json:"nome"`
		Password string `json:"senha"`
		Role     string `json:"papel"`
	}
	if !readBody(w, r, &req) {
		return
	}
	u, err := p.auth.CreateUser(req.Login, req.Name, req.Password, req.Role)
	if err != nil {
		authError(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, u)
}

func routeID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		respondError(w, http.StatusBadRequest, "id inválido")
		return 0, false
	}
	return id, true
}

func (p *panel) updateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := routeID(w, r)
	if !ok {
		return
	}
	var req struct {
		Name        string `json:"nome"`
		Role        string `json:"papel"`
		Active      bool   `json:"ativo"`
		NewPassword string `json:"nova_senha"`
		Maintainer  *bool  `json:"mantenedor"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if err := p.auth.UpdateUser(id, req.Name, req.Role, req.Active, req.NewPassword); err != nil {
		authError(w, err)
		return
	}
	if req.Maintainer != nil {
		if err := p.auth.SetMaintainer(id, *req.Maintainer); err != nil {
			authError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := routeID(w, r)
	if !ok {
		return
	}
	if err := p.auth.DeleteUser(id); err != nil {
		authError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) listKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := p.auth.ListKeys(requestUser(r).ID)
	if err != nil {
		authError(w, err)
		return
	}
	if keys == nil {
		keys = []auth.SSHKey{}
	}
	respondJSON(w, http.StatusOK, keys)
}

func (p *panel) addKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"nome"`
		Key  string `json:"chave"`
	}
	if !readBody(w, r, &req) {
		return
	}
	key, err := p.auth.AddKey(requestUser(r).ID, req.Name, req.Key)
	if err != nil {
		authError(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, key)
}

func (p *panel) deleteKey(w http.ResponseWriter, r *http.Request) {
	id, ok := routeID(w, r)
	if !ok {
		return
	}
	if err := p.auth.DeleteKey(requestUser(r).ID, id); err != nil {
		authError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
