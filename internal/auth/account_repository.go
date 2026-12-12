package auth

import (
	"context"
	"errors"

	"FlexCRM-Backend/internal/credentials"
	"FlexCRM-Backend/internal/middleware"

	"github.com/jackc/pgx/v5"
)

func (repo *RepoConn) CurrentPasswordHash(ctx context.Context, current middleware.CurrentUser) (string, error) {
	var hash string
	err := repo.conn.QueryRow(ctx, `
  SELECT password_hash FROM users WHERE id = $1 AND company_id = $2 AND is_active AND session_version = $3
 `, current.User_id, current.Company_id, current.SessionVersion).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errStaleSession
	}
	return hash, err
}

func (repo *RepoConn) UpdateCredentials(ctx context.Context, current middleware.CurrentUser, email, passwordHash *string) error {
	tag, err := repo.conn.Exec(ctx, `
  UPDATE users SET email = COALESCE($4, email), password_hash = COALESCE($5, password_hash),
    session_version = session_version + 1, updated_at = NOW()
  WHERE id = $1 AND company_id = $2 AND is_active AND session_version = $3
 `, current.User_id, current.Company_id, current.SessionVersion, email, passwordHash)
	if err != nil {
		return credentials.MapEmailConflict(err)
	}
	if tag.RowsAffected() == 0 {
		return errStaleSession
	}
	return nil
}

func (repo *RepoConn) IssuePasswordReset(ctx context.Context, email string, tokenHash []byte) (bool, error) {
	tag, err := repo.conn.Exec(ctx, `
  INSERT INTO password_resets (user_id, token_hash, session_version, expires_at)
  SELECT id, $2, session_version, NOW() + INTERVAL '30 minutes'
  FROM users WHERE email = $1 AND is_active
  ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash,
   session_version = EXCLUDED.session_version, expires_at = EXCLUDED.expires_at, requested_at = NOW()
  WHERE password_resets.session_version < EXCLUDED.session_version OR
   (password_resets.session_version = EXCLUDED.session_version AND
    password_resets.requested_at <= NOW() - INTERVAL '1 minute')
 `, email, tokenHash)
	return tag.RowsAffected() == 1, err
}

const validPasswordReset = `
 reset.token_hash = $1 AND reset.expires_at > NOW() AND account.id = reset.user_id
 AND account.is_active AND account.session_version = reset.session_version
`

func (repo *RepoConn) HasPasswordReset(ctx context.Context, tokenHash []byte) (bool, error) {
	var valid bool
	err := repo.conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM password_resets AS reset
 JOIN users AS account ON account.id = reset.user_id WHERE `+validPasswordReset+`)`, tokenHash).Scan(&valid)
	return valid, err
}

func (repo *RepoConn) ApplyPasswordReset(ctx context.Context, tokenHash []byte, passwordHash string) error {
	// Lock the reset row first so concurrent requests cannot replace it while it is being used.
	tx, err := repo.conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var locked bool
	err = tx.QueryRow(ctx, `SELECT true FROM password_resets WHERE token_hash = $1 FOR UPDATE`, tokenHash).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return errInvalidReset
	}
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
  UPDATE users AS account SET password_hash = $2, session_version = account.session_version + 1, updated_at = NOW()
  FROM password_resets AS reset WHERE `+validPasswordReset, tokenHash, passwordHash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errInvalidReset
	}
	return tx.Commit(ctx)
}
