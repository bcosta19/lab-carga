// Package sshserver exposes the top TUI over SSH without shell access.
package sshserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/bcosta19/lab-carga/internal/database"
	"github.com/charmbracelet/ssh"
	"github.com/charmbracelet/wish"
	gossh "golang.org/x/crypto/ssh"
)

const (
	revalidationInterval = 5 * time.Second
	validationTimeout    = 2 * time.Second
	userIDExtension      = "lab-carga.user-id"
)

type connectionKey struct{}

var errAccessRevoked = errors.New("acesso SSH não autorizado")

func keyOwner(ctx context.Context, b *database.DB, fingerprint string) (database.SSHUser, error) {
	ctx, cancel := context.WithTimeout(ctx, validationTimeout)
	defer cancel()
	return b.ActiveUserByFingerprint(ctx, fingerprint)
}

func watchKey(ctx context.Context, conn net.Conn, b *database.DB, fingerprint string, userID int64) {
	ticker := time.NewTicker(revalidationInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			user, err := keyOwner(ctx, b, fingerprint)
			if err != nil || user.ID != userID {
				// Close the transport, not just one of its channels, to also
				// unblock terminal I/O and prevent additional SSH sessions.
				_ = conn.Close()
				return
			}
		}
	}
}

// New creates a Wish server on the specified address. dataDir is the panel data
// directory; the Ed25519 host key is persisted in ssh_host_ed25519.
// Each authenticated session runs top; SSH commands are rejected.
// The SSH username is ignored: identity comes from the registered public key.
func New(address, dataDir string, b *database.DB, top ssh.Handler) (*ssh.Server, error) {
	if b == nil || top == nil {
		return nil, fmt.Errorf("banco e handler de sessão são obrigatórios")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, fmt.Errorf("criar diretório de dados SSH: %w", err)
	}
	return wish.NewServer(
		wish.WithAddress(address),
		wish.WithHostKeyPath(filepath.Join(dataDir, "ssh_host_ed25519")),
		ssh.WrapConn(func(ctx ssh.Context, conn net.Conn) net.Conn {
			ctx.SetValue(connectionKey{}, conn)
			return conn
		}),
		wish.WithPublicKeyAuth(func(ctx ssh.Context, key ssh.PublicKey) bool {
			user, err := keyOwner(ctx, b, gossh.FingerprintSHA256(key))
			if err != nil {
				return false
			}
			ctx.Permissions().Extensions = map[string]string{userIDExtension: strconv.FormatInt(user.ID, 10)}
			return true
		}),
		func(server *ssh.Server) error {
			server.ServerConfigCallback = func(ctx ssh.Context) *gossh.ServerConfig {
				return &gossh.ServerConfig{
					// Only start a watcher for the key whose signature was
					// verified; a client may probe several keys before that.
					VerifiedPublicKeyCallback: func(_ gossh.ConnMetadata, key gossh.PublicKey, perms *gossh.Permissions, _ string) (*gossh.Permissions, error) {
						conn, ok := ctx.Value(connectionKey{}).(net.Conn)
						if !ok || perms == nil {
							return nil, errAccessRevoked
						}
						fingerprint := gossh.FingerprintSHA256(key)
						user, err := keyOwner(ctx, b, fingerprint)
						if err != nil || strconv.FormatInt(user.ID, 10) != perms.Extensions[userIDExtension] {
							return nil, errAccessRevoked
						}
						go watchKey(ctx, conn, b, fingerprint, user.ID)
						return perms, nil
					},
				}
			}
			return nil
		},
		wish.WithMiddleware(func(_ ssh.Handler) ssh.Handler {
			return func(session ssh.Session) {
				if len(session.Command()) != 0 {
					wish.Errorln(session, "Comandos SSH não são permitidos")
					_ = session.Exit(1)
					return
				}
				top(session)
			}
		}),
	)
}
