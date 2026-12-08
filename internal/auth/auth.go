// Package auth implements local users, sessions, and SSH public keys.
package auth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

var (
	ErrNotFound           = errors.New("não encontrado")
	ErrLastAdmin          = errors.New("não é possível remover ou rebaixar o último administrador ativo")
	ErrInvalidPassword    = errors.New("a senha deve ter ao menos 8 caracteres")
	ErrInvalidCredentials = errors.New("login ou senha inválidos")
	ErrSetupClosed        = errors.New("configuração inicial encerrada")
	ErrInvalidToken       = errors.New("token inválido")
	ErrRateLimited        = errors.New("aguarde antes de tentar novamente")
	ErrInvalidData        = errors.New("dados inválidos")
	ErrLoginTaken         = errors.New("login já em uso")
	ErrPendingApproval    = errors.New("acesso aguardando liberação de um administrador")
	ErrTooManyRequests    = errors.New("há muitas solicitações de acesso pendentes; fale com um administrador")
	ErrNotConfigured      = errors.New("o laboratório ainda não foi configurado")
)

type User struct {
	ID      int64  `json:"id"`
	Login   string `json:"login"`
	Name    string `json:"nome"`
	Role    string `json:"papel"`
	Active  bool   `json:"ativo"`
	Pending bool   `json:"pendente"`
	// Maintainer is independent of the role: maintainers receive the reports and connect GitHub.
	Maintainer bool `json:"mantenedor"`
}

type SSHKey struct {
	ID          int64  `json:"id"`
	UserID      int64  `json:"usuario_id"`
	Name        string `json:"nome"`
	Key         string `json:"chave"`
	Fingerprint string `json:"impressao"`
	CreatedAt   string `json:"criada_em"`
}

type Service struct {
	db          *sql.DB
	setupMu     sync.Mutex
	setupToken  string
	attempts    loginAttempts
	passwordOps chan struct{}
	now         func() time.Time
}

func New(db *sql.DB) *Service {
	return &Service{
		db: db, now: time.Now,
		passwordOps: make(chan struct{}, maxConcurrentPasswordOps),
		attempts:    newLoginAttempts(),
	}
}

func formatTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

const maxBcryptPasswordBytes = 72

func hashPassword(s string) (string, error) {
	if len(s) > maxBcryptPasswordBytes {
		return "", bcrypt.ErrPasswordTooLong
	}
	if utf8.RuneCountInString(s) < 8 {
		return "", ErrInvalidPassword
	}
	b, err := bcrypt.GenerateFromPassword([]byte(s), bcrypt.DefaultCost)
	return string(b), err
}

func validateUser(login, name, role string) error {
	if strings.TrimSpace(login) == "" || strings.TrimSpace(name) == "" || (role != "admin" && role != "dev") {
		return ErrInvalidData
	}
	return nil
}

func (s *Service) HasUsers() (bool, error) {
	var n int
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM usuarios)").Scan(&n)
	return n != 0, err
}

func (s *Service) SetupToken() (string, error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	exists, err := s.HasUsers()
	if err != nil {
		return "", err
	}
	if exists {
		return "", ErrSetupClosed
	}
	if s.setupToken == "" {
		s.setupToken, err = randomToken()
	}
	return s.setupToken, err
}

func (s *Service) Setup(token, login, name, password string) (User, error) {
	if !s.admitPasswordOp() {
		return User{}, ErrRateLimited
	}
	defer s.releasePasswordOp()
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	exists, err := s.HasUsers()
	if err != nil {
		return User{}, err
	}
	if exists {
		return User{}, ErrSetupClosed
	}
	if s.setupToken == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.setupToken)) != 1 {
		return User{}, ErrInvalidToken
	}
	if err = validateUser(login, name, "admin"); err != nil {
		return User{}, err
	}
	h, err := hashPassword(password)
	if err != nil {
		return User{}, err
	}
	now := formatTime(s.now())
	r, err := s.db.Exec("INSERT INTO usuarios(login,nome,senha_hash,papel,ativo,mantenedor,criado_em,atualizado_em) SELECT ?,?,?, 'admin',1,1,?,? WHERE NOT EXISTS (SELECT 1 FROM usuarios)", strings.TrimSpace(login), strings.TrimSpace(name), h, now, now)
	if err != nil {
		return User{}, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return User{}, err
	}
	if n == 0 {
		return User{}, ErrSetupClosed
	}
	id, err := r.LastInsertId()
	if err != nil {
		return User{}, err
	}
	s.setupToken = ""
	return User{ID: id, Login: strings.TrimSpace(login), Name: strings.TrimSpace(name), Role: "admin", Active: true, Maintainer: true}, nil
}

func (s *Service) CreateUser(login, name, password, role string) (User, error) {
	if err := validateUser(login, name, role); err != nil {
		return User{}, err
	}
	if !s.admitPasswordOp() {
		return User{}, ErrRateLimited
	}
	defer s.releasePasswordOp()
	h, err := hashPassword(password)
	if err != nil {
		return User{}, err
	}
	login = strings.TrimSpace(login)
	name = strings.TrimSpace(name)
	now := formatTime(s.now())
	r, err := s.db.Exec("INSERT INTO usuarios(login,nome,senha_hash,papel,ativo,criado_em,atualizado_em) VALUES(?,?,?,?,1,?,?)", login, name, h, role, now, now)
	if err != nil {
		return User{}, err
	}
	id, err := r.LastInsertId()
	return User{ID: id, Login: login, Name: name, Role: role, Active: true}, err
}

// maxPendingRequests caps open access requests: the endpoint is public, so this bounds abuse.
const maxPendingRequests = 20

// RequestAccess registers an inactive dev account that only signs in after an admin approves it.
func (s *Service) RequestAccess(login, name, password string) error {
	if err := validateUser(login, name, "dev"); err != nil {
		return err
	}
	if !s.admitPasswordOp() {
		return ErrRateLimited
	}
	defer s.releasePasswordOp()
	login = strings.TrimSpace(login)
	if err := s.checkAccessRequest(login); err != nil {
		return err
	}
	h, err := hashPassword(password)
	if err != nil {
		return err
	}
	now := formatTime(s.now())
	// Recheck atomically: eligibility may change while bcrypt runs.
	r, err := s.db.Exec("INSERT INTO usuarios(login,nome,senha_hash,papel,ativo,pendente,criado_em,atualizado_em) SELECT ?,?,?,'dev',0,1,?,? WHERE "+accessRequestConditions, login, strings.TrimSpace(name), h, now, now, login, maxPendingRequests-1)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n == 1 {
		return err
	}
	// A concurrent change can make a previously rejected request eligible again.
	return cmp.Or(s.checkAccessRequest(login), ErrRateLimited)
}

const accessRequestConditions = `NOT EXISTS (SELECT 1 FROM usuarios WHERE login=?)
	AND EXISTS (SELECT 1 FROM usuarios WHERE papel='admin' AND ativo=1)
	AND NOT EXISTS (SELECT 1 FROM usuarios WHERE pendente=1 LIMIT 1 OFFSET ?)`

func (s *Service) checkAccessRequest(login string) error {
	var status int
	if err := s.db.QueryRow(`SELECT CASE
		WHEN EXISTS (SELECT 1 FROM usuarios WHERE login=?) THEN 1
		WHEN NOT EXISTS (SELECT 1 FROM usuarios WHERE papel='admin' AND ativo=1) THEN 2
		WHEN EXISTS (SELECT 1 FROM usuarios WHERE pendente=1 LIMIT 1 OFFSET ?) THEN 3
		ELSE 0 END`, login, maxPendingRequests-1).Scan(&status); err != nil {
		return err
	}
	switch status {
	case 1:
		return ErrLoginTaken
	case 2:
		return ErrNotConfigured
	case 3:
		return ErrTooManyRequests
	default:
		return nil
	}
}

type scanner interface{ Scan(...any) error }

func scanUser(row scanner) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Login, &u.Name, &u.Role, &u.Active, &u.Pending, &u.Maintainer)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func (s *Service) UserByLogin(login string) (User, error) {
	return scanUser(s.db.QueryRow("SELECT id,login,nome,papel,ativo,pendente,mantenedor FROM usuarios WHERE login=?", login))
}

func (s *Service) ListUsers() ([]User, error) {
	rows, err := s.db.Query("SELECT id,login,nome,papel,ativo,pendente,mantenedor FROM usuarios ORDER BY pendente DESC, login")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *Service) UpdateUser(id int64, name, role string, active bool, newPassword string) error {
	if err := validateUser("x", name, role); err != nil {
		return err
	}
	var h string
	var err error
	if newPassword != "" {
		if !s.admitPasswordOp() {
			return ErrRateLimited
		}
		defer s.releasePasswordOp()
		h, err = hashPassword(newPassword)
		if err != nil {
			return err
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.Exec("UPDATE usuarios SET nome=?, papel=?, ativo=?, pendente=0, senha_hash=CASE WHEN ?='' THEN senha_hash ELSE ? END, atualizado_em=? WHERE id=? AND NOT (papel='admin' AND ativo=1 AND (? != 'admin' OR ?=0) AND (SELECT count(*) FROM usuarios WHERE papel='admin' AND ativo=1)=1)", strings.TrimSpace(name), role, active, h, h, formatTime(s.now()), id, role, active)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var exists int
		if err = tx.QueryRow("SELECT count(*) FROM usuarios WHERE id=?", id).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		return ErrLastAdmin
	}
	if !active || h != "" {
		if _, err = tx.Exec("DELETE FROM sessoes WHERE usuario_id=?", id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetMaintainer marks or unmarks the user as a maintainer.
func (s *Service) SetMaintainer(id int64, maintainer bool) error {
	r, err := s.db.Exec("UPDATE usuarios SET mantenedor=?, atualizado_em=? WHERE id=?", maintainer, formatTime(s.now()), id)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, ErrNotFound)
	}
	return nil
}

func (s *Service) DeleteUser(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.Exec("DELETE FROM usuarios WHERE id=? AND NOT (papel='admin' AND ativo=1 AND (SELECT count(*) FROM usuarios WHERE papel='admin' AND ativo=1)=1)", id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var exists int
		if err = tx.QueryRow("SELECT count(*) FROM usuarios WHERE id=?", id).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		return ErrLastAdmin
	}
	return tx.Commit()
}

func (s *Service) SetPassword(id int64, password string) error {
	if !s.admitPasswordOp() {
		return ErrRateLimited
	}
	defer s.releasePasswordOp()
	h, err := hashPassword(password)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.Exec("UPDATE usuarios SET senha_hash=?, atualizado_em=? WHERE id=?", h, formatTime(s.now()), id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err = tx.Exec("DELETE FROM sessoes WHERE usuario_id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) Login(login, password, ip, userAgent string) (string, User, error) {
	if !s.admitPasswordOp() {
		return "", User{}, ErrRateLimited
	}
	defer s.releasePasswordOp()
	key := makeLoginKey(login, ip)
	now := s.now()
	if !s.attempts.begin(key, now) {
		return "", User{}, ErrRateLimited
	}
	outcome := loginAborted
	defer func() { s.attempts.finish(key, now, outcome) }()

	var u User
	var h string
	err := s.db.QueryRow("SELECT id,login,nome,papel,ativo,pendente,mantenedor,senha_hash FROM usuarios WHERE login=?", login).Scan(&u.ID, &u.Login, &u.Name, &u.Role, &u.Active, &u.Pending, &u.Maintainer, &h)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", User{}, err
	}
	if err != nil || (!u.Active && !u.Pending) || len(password) > maxBcryptPasswordBytes || bcrypt.CompareHashAndPassword([]byte(h), []byte(password)) != nil {
		outcome = loginFailed
		return "", User{}, ErrInvalidCredentials
	}
	outcome = loginVerified
	// Pending only shows after the right password, so it does not reveal which logins exist.
	if u.Pending {
		return "", User{}, ErrPendingApproval
	}
	token, err := randomToken()
	if err != nil {
		return "", User{}, err
	}
	issued := s.now()
	// Password mutations revoke existing sessions. This insert must also reject
	// credentials that changed between the read, bcrypt verification, and write.
	res, err := s.db.Exec(`INSERT INTO sessoes(token_hash,usuario_id,criada_em,expira_em,ultimo_uso,ip,agente)
		SELECT ?,id,?,?,?,?,? FROM usuarios WHERE id=? AND senha_hash=? AND ativo=1 AND pendente=0`,
		hashToken(token), formatTime(issued), formatTime(issued.Add(30*24*time.Hour)), formatTime(issued), ip, userAgent, u.ID, h)
	if err != nil {
		return "", User{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", User{}, err
	}
	if n == 0 {
		return "", User{}, ErrInvalidCredentials
	}
	return token, u, nil
}

// ValidateSession checks the current session and user without renewing their expiry.
func (s *Service) ValidateSession(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, ErrInvalidCredentials
	}
	return s.validateSession(ctx, hashToken(token), s.now())
}

func (s *Service) validateSession(ctx context.Context, hash string, now time.Time) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, "SELECT u.id,u.login,u.nome,u.papel,u.ativo,u.pendente,u.mantenedor FROM sessoes s JOIN usuarios u ON u.id=s.usuario_id WHERE s.token_hash=? AND s.expira_em>? AND u.ativo=1", hash, formatTime(now)))
	if errors.Is(err, ErrNotFound) {
		return User{}, ErrInvalidCredentials
	}
	return u, err
}

func (s *Service) Authenticate(token string) (User, error) {
	if token == "" {
		return User{}, ErrInvalidCredentials
	}
	now := s.now()
	hash := hashToken(token)
	u, err := s.validateSession(context.Background(), hash, now)
	if err != nil {
		return User{}, err
	}
	_, err = s.db.Exec("UPDATE sessoes SET ultimo_uso=?, expira_em=? WHERE token_hash=? AND ultimo_uso<=? AND expira_em>?", formatTime(now), formatTime(now.Add(30*24*time.Hour)), hash, formatTime(now.Add(-time.Minute)), formatTime(now))
	if err != nil {
		return User{}, err
	}
	return u, nil
}

func (s *Service) Logout(token string) error {
	_, err := s.db.Exec("DELETE FROM sessoes WHERE token_hash=?", hashToken(token))
	return err
}

func (s *Service) ChangePassword(id int64, token, currentPassword, newPassword string) error {
	if !s.admitPasswordOp() {
		return ErrRateLimited
	}
	defer s.releasePasswordOp()
	h, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldHash string
	err = tx.QueryRow("SELECT senha_hash FROM usuarios WHERE id=? AND ativo=1", id).Scan(&oldHash)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidCredentials
	}
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(oldHash), []byte(currentPassword)) != nil {
		return ErrInvalidCredentials
	}
	if _, err = tx.Exec("UPDATE usuarios SET senha_hash=?,atualizado_em=? WHERE id=? AND senha_hash=?", h, formatTime(s.now()), id, oldHash); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM sessoes WHERE usuario_id=? AND token_hash<>?", id, hashToken(token)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) ListKeys(id int64) ([]SSHKey, error) {
	rows, err := s.db.Query("SELECT id,usuario_id,nome,chave,impressao,criada_em FROM chaves_ssh WHERE usuario_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []SSHKey{}
	for rows.Next() {
		var k SSHKey
		if err = rows.Scan(&k.ID, &k.UserID, &k.Name, &k.Key, &k.Fingerprint, &k.CreatedAt); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func (s *Service) AddKey(id int64, name, key string) (SSHKey, error) {
	if strings.TrimSpace(name) == "" {
		return SSHKey{}, ErrInvalidData
	}
	pub, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil || len(strings.TrimSpace(string(rest))) != 0 {
		return SSHKey{}, fmt.Errorf("chave SSH inválida: %w", ErrInvalidData)
	}
	k := SSHKey{UserID: id, Name: strings.TrimSpace(name), Key: strings.TrimSpace(key), Fingerprint: ssh.FingerprintSHA256(pub), CreatedAt: formatTime(s.now())}
	r, err := s.db.Exec("INSERT INTO chaves_ssh(usuario_id,nome,chave,impressao,criada_em) VALUES(?,?,?,?,?)", k.UserID, k.Name, k.Key, k.Fingerprint, k.CreatedAt)
	if err != nil {
		return SSHKey{}, err
	}
	k.ID, err = r.LastInsertId()
	return k, err
}

func (s *Service) DeleteKey(userID, keyID int64) error {
	r, err := s.db.Exec("DELETE FROM chaves_ssh WHERE id=? AND usuario_id=?", keyID, userID)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
