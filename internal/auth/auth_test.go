package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/database"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func testService(t *testing.T) *Service {
	t.Helper()
	b, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return New(b.DB)
}

func createTestUser(t *testing.T, s *Service, login, role string) User {
	t.Helper()
	u, err := s.CreateUser(login, login, "senha segura", role)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestPasswordAndSetup(t *testing.T) {
	s := testService(t)
	token, err := s.SetupToken()
	if err != nil || token == "" {
		t.Fatalf("token: %q %v", token, err)
	}
	other, err := s.SetupToken()
	if err != nil || other != token {
		t.Fatal("token not preserved", err)
	}
	if _, err = s.Setup("errado", "admin", "Admin", "senha segura"); !errors.Is(err, ErrInvalidToken) {
		t.Fatal(err)
	}
	if _, err = s.Setup(token, "admin", "Admin", "curta"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatal(err)
	}
	u, err := s.Setup(token, "admin", "Admin", "senha segura")
	if err != nil || u.Role != "admin" {
		t.Fatal(u, err)
	}
	var hash string
	if err = s.db.QueryRow("SELECT senha_hash FROM usuarios WHERE id=?", u.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash == "senha segura" || bcrypt.CompareHashAndPassword([]byte(hash), []byte("senha segura")) != nil {
		t.Fatal("invalid hash")
	}
	if _, err = s.Setup(token, "outro", "Outro", "senha segura"); !errors.Is(err, ErrSetupClosed) {
		t.Fatal(err)
	}
}

func TestSessionExpirationRenewalAndPasswordChange(t *testing.T) {
	s := testService(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	u := createTestUser(t, s, "admin", "admin")
	token, _, err := s.Login("admin", "senha segura", "ip", "agente")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := s.Login("admin", "senha segura", "ip", "agente")
	if err != nil {
		t.Fatal(err)
	}
	var hash string
	if err = s.db.QueryRow("SELECT token_hash FROM sessoes WHERE token_hash=?", hashToken(token)).Scan(&hash); err != nil || hash == token {
		t.Fatal("token stored improperly", err)
	}
	now = now.Add(59 * time.Second)
	if _, err = s.Authenticate(token); err != nil {
		t.Fatal(err)
	}
	var usedAt string
	if err = s.db.QueryRow("SELECT ultimo_uso FROM sessoes WHERE token_hash=?", hash).Scan(&usedAt); err != nil || usedAt != formatTime(now.Add(-59*time.Second)) {
		t.Fatal(usedAt, err)
	}
	now = now.Add(time.Second)
	if got, err := s.ValidateSession(t.Context(), token); err != nil || got.ID != u.ID {
		t.Fatalf("validating session: %+v %v", got, err)
	}
	if err = s.db.QueryRow("SELECT ultimo_uso FROM sessoes WHERE token_hash=?", hash).Scan(&usedAt); err != nil || usedAt != formatTime(now.Add(-time.Minute)) {
		t.Fatalf("validation renewed session: %s %v", usedAt, err)
	}
	if _, err = s.Authenticate(token); err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow("SELECT ultimo_uso FROM sessoes WHERE token_hash=?", hash).Scan(&usedAt); err != nil || usedAt != formatTime(now) {
		t.Fatal(usedAt, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = s.ValidateSession(ctx, token); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled validation: %v", err)
	}
	if err = s.ChangePassword(u.ID, token, "senha segura", "nova senha"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ValidateSession(t.Context(), other); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if _, err = s.Authenticate(token); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * 24 * time.Hour)
	if _, err = s.Authenticate(token); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if _, _, err = s.Login("admin", "senha segura", "ip", "agente"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	token, _, err = s.Login("admin", "nova senha", "ip", "agente")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Logout(token); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authenticate(token); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
}

func TestLastAdmin(t *testing.T) {
	s := testService(t)
	a := createTestUser(t, s, "admin", "admin")
	b := createTestUser(t, s, "outro", "admin")
	if err := s.UpdateUser(a.ID, "Admin", "dev", true, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(b.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatal(err)
	}
	if err := s.UpdateUser(b.ID, "Outro", "admin", false, ""); !errors.Is(err, ErrLastAdmin) {
		t.Fatal(err)
	}
	if err := s.UpdateUser(b.ID, "Outro", "dev", true, ""); !errors.Is(err, ErrLastAdmin) {
		t.Fatal(err)
	}
	if err := s.DeleteUser(a.ID); err != nil {
		t.Fatal(err)
	}
}

func TestLoginDoesNotIssueSessionAfterPasswordChange(t *testing.T) {
	s := testService(t)
	u := createTestUser(t, s, "ana", "admin")
	changer := New(s.db)
	now := time.Now()
	calls := 0
	s.now = func() time.Time {
		calls++
		if calls == 2 {
			// Commit another operation after verification but before session insertion.
			if err := changer.SetPassword(u.ID, "nova senha"); err != nil {
				t.Fatal(err)
			}
		}
		return now
	}
	if token, _, err := s.Login("ana", "senha segura", "ip", ""); token != "" || !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("stale password must not create a session: %v", err)
	}
	var sessions int
	if err := s.db.QueryRow("SELECT count(*) FROM sessoes").Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("stale login left %d sessions: %v", sessions, err)
	}
	if _, _, err := s.Login("ana", "nova senha", "ip", ""); err != nil {
		t.Fatal(err)
	}
}

func TestAccessRequest(t *testing.T) {
	s := testService(t)
	if err := s.RequestAccess("ana", "Ana", "curta"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("before setup: %v", err)
	}
	if _, err := s.SetupToken(); err != nil {
		t.Fatal("request must not close the initial setup:", err)
	}
	createTestUser(t, s, "admin", "admin")
	if err := s.RequestAccess("ana", "Ana", "senha segura"); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestAccess("ANA", "Outra", "curta"); !errors.Is(err, ErrLoginTaken) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, _, err := s.Login("ana", "errada!!", "ip", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password must not reveal pending: %v", err)
	}
	if _, _, err := s.Login("ana", "senha segura", "ip", ""); !errors.Is(err, ErrPendingApproval) {
		t.Fatalf("pending login: %v", err)
	}
	u, err := s.UserByLogin("ana")
	if err != nil || u.Role != "dev" || u.Active || !u.Pending {
		t.Fatal(u, err)
	}
	if err = s.UpdateUser(u.ID, u.Name, u.Role, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, u, err = s.Login("ana", "senha segura", "ip", ""); err != nil || u.Pending || !u.Active {
		t.Fatal(u, err)
	}
	if err := s.RequestAccess("bia", "Bia", "senha segura"); err != nil {
		t.Fatal(err)
	}
	pending, err := s.UserByLogin("bia")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateUser(pending.ID, pending.Name, pending.Role, false, ""); err != nil {
		t.Fatal(err)
	}
	inactive, err := s.UserByLogin("bia")
	if err != nil || inactive.Pending || inactive.Active {
		t.Fatalf("conta desativada continua pendente: %+v %v", inactive, err)
	}
	if _, _, err := s.Login("bia", "senha segura", "ip", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("conta desativada não deve aguardar aprovação: %v", err)
	}
	for i := range maxPendingRequests {
		if err = s.RequestAccess(fmt.Sprint("p", i), "P", "senha segura"); err != nil {
			t.Fatal(i, err)
		}
	}
	if err = s.RequestAccess("mais", "Mais", "curta"); !errors.Is(err, ErrTooManyRequests) {
		t.Fatalf("limit: %v", err)
	}
}

func TestAccessRequestRechecksAdmission(t *testing.T) {
	s := testService(t)
	createTestUser(t, s, "admin", "admin")
	writer := New(s.db)
	s.now = func() time.Time {
		createTestUser(t, writer, "ana", "dev")
		return time.Now()
	}
	if err := s.RequestAccess("ana", "Ana", "senha segura"); !errors.Is(err, ErrLoginTaken) {
		t.Fatalf("duplicate created during hashing must reject request: %v", err)
	}
}

func TestPasswordAdmissionRejectsWithoutDB(t *testing.T) {
	s := New(nil)
	for range cap(s.passwordOps) {
		if !s.admitPasswordOp() {
			t.Fatal("could not reserve an available slot")
		}
		defer s.releasePasswordOp()
	}
	if _, _, err := s.Login("ana", "senha segura", "ip", ""); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("login at capacity: %v", err)
	}
	if _, err := s.Setup("token", "ana", "Ana", "senha segura"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("setup at capacity: %v", err)
	}
	if err := s.RequestAccess("ana", "Ana", "senha segura"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("access request at capacity: %v", err)
	}
}

func TestRateLimitAttempts(t *testing.T) {
	s := testService(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	createTestUser(t, s, "dev", "dev")
	for i := range 5 {
		if _, _, err := s.Login("dev", "incorreta", "ip", ""); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(i, err)
		}
	}
	if _, _, err := s.Login("dev", "senha segura", "ip", ""); !errors.Is(err, ErrRateLimited) {
		t.Fatal(err)
	}
	if _, _, err := s.Login("dev", "senha segura", "outro", ""); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if _, _, err := s.Login("dev", "incorreta", "ip", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if _, _, err := s.Login("dev", "senha segura", "ip", ""); !errors.Is(err, ErrRateLimited) {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if _, _, err := s.Login("dev", "senha segura", "ip", ""); err != nil {
		t.Fatal(err)
	}
}

func TestLoginAttemptStateIsBoundedAndExpires(t *testing.T) {
	limiter := newLoginAttempts()
	now := time.Now()
	for i := range maxLoginAttempts + 1 {
		key := makeLoginKey(fmt.Sprint(i), "ip")
		if !limiter.begin(key, now) {
			t.Fatalf("new key %d was not admitted", i)
		}
		if limiter.begin(key, now) {
			t.Fatal("parallel attempt for the same login and IP was admitted")
		}
		limiter.finish(key, now, loginFailed)
	}
	if len(limiter.entries) != maxLoginAttempts || len(limiter.busy) != 0 {
		t.Fatalf("attempt count: %d, in-flight: %d", len(limiter.entries), len(limiter.busy))
	}
	key := makeLoginKey("expirou", "ip")
	if !limiter.begin(key, now.Add(loginAttemptTTL)) {
		t.Fatal("key was not admitted after TTL")
	}
	limiter.finish(key, now.Add(loginAttemptTTL), loginVerified)
	if len(limiter.entries) != 0 || len(limiter.busy) != 0 {
		t.Fatal("expired keys were retained")
	}
}

// Cheap failures for other logins must not evict a target's active lockout.
func TestLoginLockoutSurvivesTableFlood(t *testing.T) {
	limiter := newLoginAttempts()
	now := time.Now()
	target := makeLoginKey("admin", "ip")
	for range 5 {
		limiter.begin(target, now)
		limiter.finish(target, now, loginFailed)
	}
	for i := range maxLoginAttempts {
		key := makeLoginKey(fmt.Sprint(i), "ip")
		limiter.begin(key, now)
		limiter.finish(key, now, loginFailed)
	}
	if len(limiter.entries) != maxLoginAttempts {
		t.Fatalf("attempt count: %d", len(limiter.entries))
	}
	if limiter.begin(target, now) {
		t.Fatal("lockout reset by filling the attempt table")
	}
}

func TestSSHKeys(t *testing.T) {
	s := testService(t)
	u := createTestUser(t, s, "dev", "dev")
	other := createTestUser(t, s, "outro", "dev")
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	k, err := s.AddKey(u.ID, "notebook", string(ssh.MarshalAuthorizedKey(key)))
	if err != nil || !strings.HasPrefix(k.Fingerprint, "SHA256:") {
		t.Fatal(k, err)
	}
	list, err := s.ListKeys(u.ID)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if err = s.DeleteKey(other.ID, k.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err = s.DeleteKey(u.ID, k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AddKey(u.ID, "x", "inválida"); !errors.Is(err, ErrInvalidData) {
		t.Fatal(err)
	}
}
