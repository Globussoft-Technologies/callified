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

var ErrAdminPersonalAccounts = errors.New("remove or transfer this admin's personal provider accounts before deletion")

func deletedAdminIdentityAction(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return "admin.deleted_key:" + base64.RawURLEncoding.EncodeToString(sum[:])
}

// Legacy JWTs did not carry a user ID. Retain an identity tombstone in the
// audit ledger so recreating the email cannot revive those old credentials.
func (d *DB) DeletedAdminIdentity(ctx context.Context, email string) (bool, error) {
	var deleted bool
	err := d.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM superadmin_audit_events WHERE action=?)`, deletedAdminIdentityAction(email)).Scan(&deleted)
	return deleted, err
}

// DeleteTenantAdmin removes a tenant login, preserving shared organization and
// billing records. The organization lock serializes concurrent admin removals.
func (d *DB) DeleteTenantAdmin(ctx context.Context, orgID, userID, actorID int64, protectedEmail string) error {
	if userID == actorID {
		return ErrAdminAccessProtected
	}
	tx, err := d.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id=? FOR UPDATE`, orgID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAdminAccessNotFound
		}
		return err
	}
	var email string
	var active, protected bool
	err = tx.QueryRowContext(ctx, `SELECT email,COALESCE(is_active,1),LOWER(email)=LOWER(?) FROM users WHERE id=? AND org_id=? AND role='Admin' FOR UPDATE`, protectedEmail, userID, orgID).Scan(&email, &active, &protected)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAdminAccessNotFound
	}
	if err != nil {
		return err
	}
	if protected {
		return ErrAdminAccessProtected
	}
	if active {
		var other bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE org_id=? AND id<>? AND role='Admin' AND COALESCE(is_active,1)=1)`, orgID, userID).Scan(&other); err != nil {
			return err
		}
		if !other {
			return ErrLastActiveTenantAdmin
		}
	}
	var subscribed bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM admin_subscriptions s LEFT JOIN admin_subscription_owners bo ON bo.subscription_id=s.id WHERE (bo.owner_user_id=? AND bo.owner_org_id=? OR bo.subscription_id IS NULL AND s.admin_email=?) AND s.is_active=1 AND s.expires_at>UTC_TIMESTAMP())`, userID, orgID, email).Scan(&subscribed); err != nil {
		return err
	}
	if subscribed {
		return ErrAdminBillingNeedsReview
	}
	var personalAccounts bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM org_exotel_accounts WHERE user_id=? AND org_id=?)`, userID, orgID).Scan(&personalAccounts); err != nil {
		return err
	}
	if personalAccounts {
		return ErrAdminPersonalAccounts
	}
	if err = bumpSessionVersion(ctx, tx, userID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM password_reset_tokens WHERE user_id=?`, userID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM account_usernames WHERE email=?`, email); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM users WHERE id=? AND org_id=? AND role='Admin'`, userID, orgID); err != nil {
		return err
	}
	if err = writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("admin.deleted:%d", userID)); err != nil {
		return err
	}
	if err = writeSuperAdminAudit(ctx, tx, actorID, orgID, deletedAdminIdentityAction(email)); err != nil {
		return err
	}
	return tx.Commit()
}
