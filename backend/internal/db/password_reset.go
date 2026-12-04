package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrResetUnavailable = errors.New("active reset account not found")
	ErrResetCooldown    = errors.New("please wait one minute before requesting another reset link")
	ErrInvalidReset     = errors.New("invalid or expired reset token")
)

type AdminResetRequest struct {
	OrgID          int64
	ActorID        int64
	ProtectedEmail string
}

const passwordResetSchema = `CREATE TABLE IF NOT EXISTS password_reset_tokens (
	id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
	user_id BIGINT NOT NULL,
	token VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
	expires_at DATETIME NOT NULL,
	used TINYINT(1) NOT NULL DEFAULT 0,
	UNIQUE KEY idx_password_reset_token (token),
	KEY idx_password_reset_user_expiry (user_id,expires_at)
) ENGINE=InnoDB`

func resetTokenDigest(token string) string {
	hash := sha256.Sum256([]byte(token))
	// Fit within the legacy token width. The prefix cannot appear in emailed tokens.
	return "v1$" + base64.RawURLEncoding.EncodeToString(hash[:30])
}

// IssueResetToken serializes issuance per user, including public requests.
func (d *DB) IssueResetToken(ctx context.Context, userID int64, token string, admin *AdminResetRequest) (int64, string, error) {
	tx, err := d.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()
	var email, role string
	var orgID int64
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT email,COALESCE(role,''),COALESCE(org_id,0),COALESCE(is_active,1) FROM users WHERE id=? FOR UPDATE`, userID).
		Scan(&email, &role, &orgID, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrResetUnavailable
	}
	if err != nil {
		return 0, "", err
	}
	if !active || (admin != nil && (orgID != admin.OrgID || role != "Admin")) {
		return 0, "", ErrResetUnavailable
	}
	if admin != nil && (userID == admin.ActorID || strings.EqualFold(email, admin.ProtectedEmail)) {
		return 0, "", ErrAdminAccessProtected
	}
	var recent bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM password_reset_tokens
		WHERE user_id=? AND expires_at > DATE_ADD(NOW(), INTERVAL 59 MINUTE))`, userID).Scan(&recent)
	if err != nil {
		return 0, "", err
	}
	if recent {
		return 0, "", ErrResetCooldown
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO password_reset_tokens (user_id,token,expires_at)
		VALUES (?,?,DATE_ADD(NOW(), INTERVAL 1 HOUR))`, userID, resetTokenDigest(token))
	if err != nil {
		return 0, "", err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", err
	}
	if admin != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO superadmin_audit_events (actor_user_id,target_org_id,action) VALUES (?,?,?)`,
			admin.ActorID, orgID, fmt.Sprintf("admin.password_reset_requested:%d", userID)); err != nil {
			return 0, "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, "", err
	}
	return id, email, nil
}

func (d *DB) InvalidateResetToken(ctx context.Context, id int64) error {
	_, err := d.pool.ExecContext(ctx, `UPDATE password_reset_tokens SET used=1 WHERE id=?`, id)
	return err
}

// RedeemResetToken locks the user before mutating tokens, as issuance does.
// Legacy plaintext tokens remain redeemable until their original expiration.
func (d *DB) RedeemResetToken(ctx context.Context, token, newPassword string) error {
	tx, err := d.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	digest := resetTokenDigest(token)
	var id, userID int64
	err = tx.QueryRowContext(ctx, `SELECT id,user_id FROM password_reset_tokens
		WHERE token IN (?,?) AND BINARY token IN (?,?) AND COALESCE(used,0)=0 AND expires_at>NOW()
		LIMIT 1`, digest, token, digest, token).Scan(&id, &userID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidReset
	}
	if err != nil {
		return err
	}
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(is_active,1) FROM users WHERE id=? FOR UPDATE`, userID).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidReset
	}
	if err != nil {
		return err
	}
	if !active {
		return ErrInvalidReset
	}
	res, err := tx.ExecContext(ctx, `UPDATE password_reset_tokens SET used=1
		WHERE id=? AND user_id=? AND COALESCE(used,0)=0 AND expires_at>NOW()`, id, userID)
	if err != nil {
		return err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrInvalidReset
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE id=?`, hash, userID); err != nil {
		return err
	}
	if err := bumpSessionVersion(ctx, tx, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE password_reset_tokens SET used=1 WHERE user_id=? AND COALESCE(used,0)=0`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateUserPassword replaces a user's bcrypt hash.
func (d *DB) UpdateUserPassword(userID int64, hash string) error {
	ctx := context.Background()
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE id=?`, hash, userID); err != nil {
		return err
	}
	if err := bumpSessionVersion(ctx, tx, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE password_reset_tokens SET used=1 WHERE user_id=? AND COALESCE(used,0)=0`, userID); err != nil {
		return err
	}
	return tx.Commit()
}
