package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const billingOwnershipSchema = `CREATE TABLE IF NOT EXISTS admin_subscription_owners (
	subscription_id BIGINT PRIMARY KEY,
	owner_org_id BIGINT NOT NULL,
	owner_user_id BIGINT NOT NULL UNIQUE,
	billing_contact_email VARCHAR(255) NOT NULL,
	INDEX idx_subscription_owner_org (owner_org_id,owner_user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`

// A mapped subscription never falls back to the billing email. Unmapped rows
// keep legacy behavior until they are reconciled.
const billingOwnerJoin = ` LEFT JOIN admin_subscription_owners bo ON bo.subscription_id=s.id
	LEFT JOIN users u ON (bo.subscription_id IS NOT NULL AND u.id=bo.owner_user_id AND u.org_id=bo.owner_org_id)
		OR (bo.subscription_id IS NULL AND u.email=s.admin_email) `

var ErrBillingOwnershipConflict = errors.New("subscription belongs to a different billing owner; review ownership first")

func linkSubscriptionOwner(ctx context.Context, tx *sql.Tx, id, orgID, userID int64, initialContact string) error {
	if orgID == 0 || userID == 0 {
		return nil
	}
	var existing int64
	err := tx.QueryRowContext(ctx, `SELECT subscription_id FROM admin_subscription_owners WHERE subscription_id=? FOR UPDATE`, id).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO admin_subscription_owners (subscription_id,owner_org_id,owner_user_id,billing_contact_email) VALUES (?,?,?,?)`, id, orgID, userID, initialContact)
	} else if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE admin_subscription_owners SET owner_org_id=?,owner_user_id=? WHERE subscription_id=?`, orgID, userID, id)
	}
	return err
}

func subscriptionOwnerForEmail(ctx context.Context, tx *sql.Tx, email string) (orgID, userID int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT org_id,id FROM users WHERE email=? AND org_id>0 AND role='Admin' FOR UPDATE`, email).Scan(&orgID, &userID)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

// ReconcileSubscriptionOwner links a reviewed legacy record without touching
// its plan, contact, credit balance, or feature flags.
func (d *DB) ReconcileSubscriptionOwner(ctx context.Context, id, orgID, userID, actorID int64) error {
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var org string
	if err := lockSuperAdminOrg(ctx, tx, orgID, &org); err != nil {
		return err
	}
	var email, contact string
	err = tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id=? AND org_id=? AND role='Admin' AND is_active=1 FOR UPDATE`, userID, orgID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAdminAccessNotFound
	}
	if err != nil {
		return err
	}
	var mapped bool
	err = tx.QueryRowContext(ctx, `SELECT s.admin_email,EXISTS(SELECT 1 FROM admin_subscription_owners bo
		WHERE bo.subscription_id=s.id OR bo.owner_user_id=?)
		FROM admin_subscriptions s WHERE s.id=? FOR UPDATE`, userID, id).Scan(&contact, &mapped)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBillingOwnershipConflict
	}
	if err != nil {
		return err
	}
	if mapped || !strings.EqualFold(email, contact) {
		return ErrBillingOwnershipConflict
	}
	if err := linkSubscriptionOwner(ctx, tx, id, orgID, userID, contact); err != nil {
		return err
	}
	if err := writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("billing.owner_linked:%d:%d", id, userID)); err != nil {
		return err
	}
	return tx.Commit()
}
