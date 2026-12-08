package sshserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/database"
	"github.com/charmbracelet/ssh"
	gossh "golang.org/x/crypto/ssh"
)

func newTestKey(t *testing.T) gossh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestSQLiteAuthentication(t *testing.T) {
	root := t.TempDir()
	b, err := database.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	active, inactive, unknown := newTestKey(t), newTestKey(t), newTestKey(t)
	for i, key := range []gossh.Signer{active, inactive} {
		id := i + 1
		_, err = b.DB.Exec(`INSERT INTO usuarios (id, login, nome, senha_hash, papel, ativo, criado_em, atualizado_em) VALUES (?, ?, ?, '', 'dev', ?, '', '')`, id, key.PublicKey().Type()+string(rune('0'+id)), "Usuário", 1-i)
		if err != nil {
			t.Fatal(err)
		}
		_, err = b.DB.Exec(`INSERT INTO chaves_ssh (usuario_id, nome, chave, impressao, criada_em) VALUES (?, '', ?, ?, '')`, id, string(gossh.MarshalAuthorizedKey(key.PublicKey())), gossh.FingerprintSHA256(key.PublicKey()))
		if err != nil {
			t.Fatal(err)
		}
	}
	dataDir := filepath.Join(root, "dados")
	server, err := New("127.0.0.1:0", dataDir, b, func(s ssh.Session) { _, _ = s.Write([]byte("top")) })
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := os.ReadFile(filepath.Join(dataDir, "ssh_host_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := New("127.0.0.1:0", dataDir, b, func(ssh.Session) {})
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Close()
	hostKeyAfter, err := os.ReadFile(filepath.Join(dataDir, "ssh_host_ed25519"))
	if err != nil || string(hostKey) != string(hostKeyAfter) {
		t.Fatalf("host key did not persist: %v", err)
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	for _, tc := range []struct {
		name     string
		auth     []gossh.AuthMethod
		accepted bool
	}{
		{"active key", []gossh.AuthMethod{gossh.PublicKeys(active)}, true},
		{"inactive key", []gossh.AuthMethod{gossh.PublicKeys(inactive)}, false},
		{"unknown key", []gossh.AuthMethod{gossh.PublicKeys(unknown)}, false},
		{"password", []gossh.AuthMethod{gossh.Password("senha")}, false},
		{"no auth", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := gossh.Dial("tcp", listener.Addr().String(), &gossh.ClientConfig{User: "qualquer", Auth: tc.auth, HostKeyCallback: gossh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second})
			if (err == nil) != tc.accepted {
				t.Fatalf("accepted=%v, err=%v", tc.accepted, err)
			}
			if err == nil {
				defer client.Close()
				session, err := client.NewSession()
				if err != nil {
					t.Fatal(err)
				}
				defer session.Close()
				if out, err := session.Output("id"); err == nil || string(out) == "top" {
					t.Fatalf("SSH command accepted: out=%q err=%v", out, err)
				}
				topSession, err := client.NewSession()
				if err != nil {
					t.Fatal(err)
				}
				defer topSession.Close()
				stdout, err := topSession.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err = topSession.Shell(); err != nil {
					t.Fatal(err)
				}
				content, err := io.ReadAll(stdout)
				if err != nil || string(content) != "top" {
					t.Fatalf("top session: out=%q err=%v", content, err)
				}
			}
		})
	}
}

func TestRevocationClosesSSHConnection(t *testing.T) {
	for _, tc := range []struct {
		name string
		sql  string
		idle bool
	}{
		{"removed key", "DELETE FROM chaves_ssh", false},
		{"disabled account", "UPDATE usuarios SET ativo = 0", false},
		{"deleted account", "DELETE FROM usuarios", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			b, err := database.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			key := newTestKey(t)
			if _, err := b.DB.Exec(`INSERT INTO usuarios (id, login, nome, senha_hash, papel, ativo, criado_em, atualizado_em) VALUES (1, 'dev', 'Usuário', '', 'dev', 1, '', '')`); err != nil {
				t.Fatal(err)
			}
			if _, err := b.DB.Exec(`INSERT INTO chaves_ssh (usuario_id, nome, chave, impressao, criada_em) VALUES (1, '', ?, ?, '')`, string(gossh.MarshalAuthorizedKey(key.PublicKey())), gossh.FingerprintSHA256(key.PublicKey())); err != nil {
				t.Fatal(err)
			}
			started := make(chan struct{})
			ended := make(chan struct{})
			server, err := New("127.0.0.1:0", filepath.Join(root, "dados"), b, func(s ssh.Session) {
				defer close(ended)
				close(started)
				<-s.Context().Done()
			})
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", server.Addr)
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = server.Serve(listener) }()
			defer server.Close()
			client, err := gossh.Dial("tcp", listener.Addr().String(), &gossh.ClientConfig{
				User: "dev", Auth: []gossh.AuthMethod{gossh.PublicKeys(key)}, HostKeyCallback: gossh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if !tc.idle {
				s, err := client.NewSession()
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				if err := s.Shell(); err != nil {
					t.Fatal(err)
				}
				select {
				case <-started:
				case <-time.After(3 * time.Second):
					t.Fatal("SSH monitor did not start")
				}
			}
			if _, err := b.DB.Exec(tc.sql); err != nil {
				t.Fatal(err)
			}
			disconnected := make(chan struct{})
			go func() { _ = client.Wait(); close(disconnected) }()
			deadline := time.NewTimer(revalidationInterval + validationTimeout + 3*time.Second)
			defer deadline.Stop()
			select {
			case <-disconnected:
			case <-deadline.C:
				t.Fatal("revoked SSH connection stayed open")
			}
			if !tc.idle {
				select {
				case <-ended:
				case <-deadline.C:
					t.Fatal("revoked SSH monitor kept running")
				}
			}
		})
	}
}
