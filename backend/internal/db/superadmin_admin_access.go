package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var (
	ErrAdminAccessNotFound     = errors.New("active tenant admin not found")
	ErrAdminAccessProtected    = errors.New("protected administrator")
	ErrLastActiveTenantAdmin   = errors.New("organization must retain an active admin")
	ErrAdminBillingNeedsReview = errors.New("resolve this admin's active subscription before removing access")
	ErrBillingRecipientHasPlan = errors.New("replacement admin already has a subscription")
	ErrBillingPlanNotActive    = errors.New("source admin has no active subscription")
	ErrBillingSameAdmin        = errors.New("select a different replacement admin")
)

type SuperAdminTenantAdmin struct {
	Username            string `json:"username"`
	ID                  int64  `json:"id"`
	Email               string `json:"email"`
	FullName            string `json:"full_name"`
	Inactive            bool   `json:"inactive"`
	HasLiveSubscription bool   `json:"has_live_subscription"`
	HasSubscription     bool   `json:"has_subscription"`
}

// TransferTenantAdminSubscription preserves the subscription ID, plan, expiry,
// and org credit balance. Both identities are locked and resolved by user ID.
func (d *DB) TransferTenantAdminSubscription(ctx context.Context, orgID, sourceID, targetID, actorID int64) error {
	if sourceID == targetID {
		return ErrBillingSameAdmin
	}
	tx, err := d.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var lockedOrg int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id=? FOR UPDATE`, orgID).Scan(&lockedOrg); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAdminAccessNotFound
		}
		return err
	}
	lookup := func(id int64) (string, error) {
		var email string
		err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id=? AND org_id=? AND role='Admin' AND is_active=1 FOR UPDATE`, id, orgID).Scan(&email)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrAdminAccessNotFound
		}
		return email, err
	}
	source, err := lookup(sourceID)
	if err != nil {
		return err
	}
	target, err := lookup(targetID)
	if err != nil {
		return err
	}
	var subscriptionID int64
	var plan, contact string
	err = tx.QueryRowContext(ctx, `SELECT s.id,COALESCE(s.plan,'standard'),s.admin_email FROM admin_subscriptions s
		LEFT JOIN admin_subscription_owners bo ON bo.subscription_id=s.id
		WHERE (bo.owner_user_id=? AND bo.owner_org_id=? OR bo.subscription_id IS NULL AND s.admin_email=?)
		AND s.is_active=1 AND s.expires_at>UTC_TIMESTAMP() FOR UPDATE`, sourceID, orgID, source).Scan(&subscriptionID, &plan, &contact)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBillingPlanNotActive
	}
	if err != nil {
		return err
	}
	var targetHasPlan bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM admin_subscriptions s LEFT JOIN admin_subscription_owners bo ON bo.subscription_id=s.id
		WHERE s.admin_email=? OR bo.owner_user_id=?)`, target, targetID).Scan(&targetHasPlan); err != nil {
		return err
	}
	if targetHasPlan {
		return ErrBillingRecipientHasPlan
	}
	if _, err := tx.ExecContext(ctx, `UPDATE admin_subscriptions SET admin_email=? WHERE id=?`, target, subscriptionID); err != nil {
		return err
	}
	if err := linkSubscriptionOwner(ctx, tx, subscriptionID, orgID, targetID, contact); err != nil {
		return err
	}
	if plan == "manual" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_feature_flags (email,hide_ai_features) VALUES (?,1)
			ON DUPLICATE KEY UPDATE hide_ai_features=1`, target); err != nil {
			return err
		}
	}
	action := fmt.Sprintf("billing.transfer:%x:%x:%x", subscriptionID, sourceID, targetID)
	if _, err := tx.ExecContext(ctx, `INSERT INTO superadmin_audit_events (actor_user_id,target_org_id,action) VALUES (?,?,?)`, actorID, orgID, action); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) ListActiveTenantAdmins(ctx context.Context, orgID int64) ([]SuperAdminTenantAdmin, error) {
	rows, err := d.pool.QueryContext(ctx, `SELECT u.id,u.email,COALESCE(u.full_name,''),COALESCE((SELECT a.username FROM account_usernames a WHERE a.email COLLATE utf8mb4_unicode_ci=u.email COLLATE utf8mb4_unicode_ci),''),NOT COALESCE(u.is_active,1), EXISTS (
		SELECT 1 FROM admin_subscriptions s LEFT JOIN admin_subscription_owners bo ON bo.subscription_id=s.id
		WHERE (bo.owner_user_id=u.id AND bo.owner_org_id=u.org_id OR bo.subscription_id IS NULL AND s.admin_email=u.email)
		AND s.is_active=1 AND s.expires_at>UTC_TIMESTAMP()),
		EXISTS (SELECT 1 FROM admin_subscriptions s LEFT JOIN admin_subscription_owners bo ON bo.subscription_id=s.id
		WHERE s.admin_email=u.email OR bo.owner_user_id=u.id)
		FROM users u WHERE u.org_id=? AND u.role='Admin' ORDER BY u.is_active DESC,u.id LIMIT 100`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	admins := make([]SuperAdminTenantAdmin, 0)
	for rows.Next() {
		var admin SuperAdminTenantAdmin
		if err := rows.Scan(&admin.ID, &admin.Email, &admin.FullName, &admin.Username, &admin.Inactive, &admin.HasLiveSubscription, &admin.HasSubscription); err != nil {
			return nil, err
		}
		admins = append(admins, admin)
	}
	return admins, rows.Err()
}

// RevokeTenantAdminAccess disables one login without deleting any tenant data.
func (d *DB) RevokeTenantAdminAccess(ctx context.Context, orgID, userID, actorID int64, protectedEmail string) error {
	if userID == actorID {
		return ErrAdminAccessProtected
	}
	tx, err := d.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id=? FOR UPDATE`, orgID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAdminAccessNotFound
		}
		return err
	}
	var email string
	var protected bool
	err = tx.QueryRowContext(ctx, `SELECT email, LOWER(email)=LOWER(?) FROM users
		WHERE id=? AND org_id=? AND role='Admin' AND is_active=1 FOR UPDATE`, protectedEmail, userID, orgID).Scan(&email, &protected)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAdminAccessNotFound
	}
	if err != nil {
		return err
	}
	if protected {
		return ErrAdminAccessProtected
	}
	var otherActive, hasSubscription bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE org_id=? AND id<>?
		AND role='Admin' AND is_active=1)`, orgID, userID).Scan(&otherActive); err != nil {
		return err
	}
	if !otherActive {
		return ErrLastActiveTenantAdmin
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM admin_subscriptions s LEFT JOIN admin_subscription_owners bo ON bo.subscription_id=s.id
		WHERE (bo.owner_user_id=? AND bo.owner_org_id=? OR bo.subscription_id IS NULL AND s.admin_email=?)
		AND s.is_active=1 AND s.expires_at>UTC_TIMESTAMP())`, userID, orgID, email).Scan(&hasSubscription); err != nil {
		return err
	}
	if hasSubscription {
		return ErrAdminBillingNeedsReview
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET is_active=0 WHERE id=? AND org_id=?`, userID, orgID); err != nil {
		return err
	}
	if err := bumpSessionVersion(ctx, tx, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE password_reset_tokens SET used=1 WHERE user_id=? AND COALESCE(used,0)=0`, userID); err != nil {
		return err
	}
	action := fmt.Sprintf("admin.access_revoked:%d", userID)
	if _, err := tx.ExecContext(ctx, `INSERT INTO superadmin_audit_events (actor_user_id,target_org_id,action) VALUES (?,?,?)`, actorID, orgID, action); err != nil {
		return err
	}
	return tx.Commit()
}
