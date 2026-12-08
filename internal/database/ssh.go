package database

import "context"

// SSHUser identifies the active user who owns a public SSH key.
type SSHUser struct {
	ID    int64
	Login string
	Name  string
	Role  string
}

// ActiveUserByFingerprint looks up the SHA256 fingerprint of a registered SSH key.
// Returns sql.ErrNoRows when no matching key for an active user exists.
func (b *DB) ActiveUserByFingerprint(ctx context.Context, fingerprint string) (SSHUser, error) {
	var user SSHUser
	err := b.DB.QueryRowContext(ctx, `SELECT u.id, u.login, u.nome, u.papel
		FROM usuarios u JOIN chaves_ssh c ON c.usuario_id = u.id
		WHERE c.impressao = ? AND u.ativo = 1`, fingerprint).
		Scan(&user.ID, &user.Login, &user.Name, &user.Role)
	return user, err
}
