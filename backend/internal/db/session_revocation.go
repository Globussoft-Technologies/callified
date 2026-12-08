package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const sessionVersionSchema = `CREATE TABLE IF NOT EXISTS user_session_versions (
	user_id BIGINT NOT NULL PRIMARY KEY,
	version BIGINT NOT NULL
) ENGINE=InnoDB`

func bumpSessionVersion(ctx context.Context, tx *sql.Tx, userID int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO user_session_versions (user_id,version) VALUES (?,1)
		ON DUPLICATE KEY UPDATE version=version+1`, userID)
	return err
}

func (d *DB) UserSessionValid(ctx context.Context, userID, version int64) bool {
	if userID <= 0 {
		return false
	}
	var current int64
	err := d.pool.QueryRowContext(ctx, `SELECT COALESCE(s.version,0) FROM users u
		LEFT JOIN user_session_versions s ON s.user_id=u.id WHERE u.id=? AND COALESCE(u.is_active,1)=1`, userID).Scan(&current)
	return err == nil && current == version
}

// Read after locking the user row, which serializes changes with revocation and restoration.
func tenantAdminAccessRevoked(ctx context.Context, tx *sql.Tx, orgID, userID int64) (bool, error) {
	revoked := fmt.Sprintf("admin.access_revoked:%d", userID)
	var lastAction string
	err := tx.QueryRowContext(ctx, `SELECT action FROM superadmin_audit_events
		WHERE target_org_id=? AND action IN (?,?) ORDER BY id DESC LIMIT 1`,
		orgID, revoked, fmt.Sprintf("admin.access_restored:%d", userID)).Scan(&lastAction)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return lastAction == revoked, err
}

func lockTenantEditableUser(tx *sql.Tx, orgID, userID int64) (string, error) {
	var email string
	if err := tx.QueryRow(`SELECT email FROM users WHERE id=? AND org_id=? FOR UPDATE`, userID, orgID).Scan(&email); err != nil {
		return "", err
	}
	revoked, err := tenantAdminAccessRevoked(context.Background(), tx, orgID, userID)
	if err != nil {
		return "", err
	}
	if revoked {
		return "", ErrAdminAccessProtected
	}
	return email, nil
}

func (d *DB) ManageTenantAdminSession(ctx context.Context, orgID, userID, actorID int64, protectedEmail string, restore bool) error {
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name string
	if err := lockSuperAdminOrg(ctx, tx, orgID, &name); err != nil {
		return err
	}
	var active, protected bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(is_active,1),LOWER(email)=LOWER(?) FROM users
		WHERE id=? AND org_id=? AND role='Admin' FOR UPDATE`, protectedEmail, userID, orgID).Scan(&active, &protected)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAdminAccessNotFound
	}
	if err != nil {
		return err
	}
	if protected || userID == actorID {
		return ErrAdminAccessProtected
	}
	if active == restore {
		return ErrOrgState
	}
	action := "admin.sessions_revoked"
	if restore {
		var suspended bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM organization_suspensions WHERE org_id=?)`, orgID).Scan(&suspended); err != nil {
			return err
		}
		if suspended {
			return ErrOrgState
		}
		revoked, err := tenantAdminAccessRevoked(ctx, tx, orgID, userID)
		if err != nil {
			return err
		}
		if !revoked {
			return ErrOrgState
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET is_active=1 WHERE id=? AND org_id=?`, userID, orgID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE password_reset_tokens SET used=1 WHERE user_id=? AND COALESCE(used,0)=0`, userID); err != nil {
			return err
		}
		action = "admin.access_restored"
	}
	if err := bumpSessionVersion(ctx, tx, userID); err != nil {
		return err
	}
	if err := writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("%s:%d", action, userID)); err != nil {
		return err
	}
	return tx.Commit()
}
