package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AdminSubscription mirrors the admin_subscriptions table row.
type AdminSubscription struct {
	ID                  int64     `json:"id"`
	AdminEmail          string    `json:"admin_email"`
	ExpiresAt           time.Time `json:"expires_at"`
	Plan                string    `json:"plan"`
	IsActive            bool      `json:"is_active"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
	OrgID               int64
	AdminUserID         int64
	OwnerLinked         bool
	OwnerEmail          string
	BillingContactEmail string
	LastLoginAt         string
	Minutes             int
}

// EnsureAdminSubscriptionsTable creates the admin_subscriptions table if it doesn't exist.
func (d *DB) EnsureAdminSubscriptionsTable() error {
	_, err := d.pool.Exec(`
		CREATE TABLE IF NOT EXISTS admin_subscriptions (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			admin_email VARCHAR(255) NOT NULL UNIQUE,
			expires_at DATETIME NOT NULL,
			plan VARCHAR(50) DEFAULT 'standard',
			is_active BOOLEAN DEFAULT TRUE,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			INDEX idx_admin_email (admin_email),
			INDEX idx_expires_at (expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	`)
	return err
}

// GetAdminSubscriptionByEmail fetches a subscription by admin email. Returns nil, nil when not found.
func (d *DB) GetAdminSubscriptionByEmail(email string) (*AdminSubscription, error) {
	row := d.pool.QueryRow(
		`SELECT s.id, s.admin_email, s.expires_at, COALESCE(s.plan,'standard'), s.is_active, s.created_at,s.updated_at,
		 COALESCE(bo.owner_org_id,u.org_id,0), COALESCE(bo.owner_user_id,u.id,0), bo.subscription_id IS NOT NULL,
		 COALESCE(u.email,''), COALESCE(bo.billing_contact_email,s.admin_email)
		 FROM admin_subscriptions s`+billingOwnerJoin+`WHERE u.email=? OR (bo.subscription_id IS NULL AND s.admin_email=?)
		 ORDER BY (bo.subscription_id IS NOT NULL) DESC LIMIT 1`, email, email)
	s := &AdminSubscription{}
	var expiresAt sql.NullTime
	var createdAt sql.NullTime
	var updatedAt sql.NullTime
	err := row.Scan(&s.ID, &s.AdminEmail, &expiresAt, &s.Plan, &s.IsActive, &createdAt, &updatedAt,
		&s.OrgID, &s.AdminUserID, &s.OwnerLinked, &s.OwnerEmail, &s.BillingContactEmail)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if expiresAt.Valid {
		s.ExpiresAt = expiresAt.Time
	}
	if createdAt.Valid {
		s.CreatedAt = createdAt.Time
	}
	if updatedAt.Valid {
		s.UpdatedAt = updatedAt.Time
	}
	return s, nil
}

// CreateAdminSubscription inserts a new subscription.
func (d *DB) CreateAdminSubscription(adminEmail string, expiresAt time.Time, plan string) (int64, error) {
	if plan == "" {
		plan = "standard"
	}
	ctx := context.Background()
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	orgID, userID, err := subscriptionOwnerForEmail(ctx, tx, adminEmail)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO admin_subscriptions (admin_email, expires_at, plan) VALUES (?, ?, ?)`,
		adminEmail, expiresAt, plan,
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := linkSubscriptionOwner(ctx, tx, id, orgID, userID, adminEmail); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// UpdateAdminSubscription updates an existing subscription by admin email.
func (d *DB) UpdateAdminSubscription(adminEmail string, expiresAt time.Time, plan string, isActive bool) error {
	if plan == "" {
		plan = "standard"
	}
	_, err := d.pool.Exec(
		`UPDATE admin_subscriptions SET expires_at = ?, plan = ?, is_active = ? WHERE admin_email = ?`,
		expiresAt, plan, isActive, adminEmail,
	)
	return err
}

// CreateOrUpdateAdminSubscription creates a subscription if it doesn't exist, otherwise updates it.
func (d *DB) CreateOrUpdateAdminSubscription(adminEmail string, expiresAt time.Time, plan string, isActive bool) error {
	existing, err := d.GetAdminSubscriptionByEmail(adminEmail)
	if err != nil {
		return err
	}
	if existing == nil {
		_, err = d.CreateAdminSubscription(adminEmail, expiresAt, plan)
		return err
	}
	return d.UpdateAdminSubscription(adminEmail, expiresAt, plan, isActive)
}

// SaveAuditedAdminSubscription retains the legacy email billing contract but
// commits the subscription change and audit event in the same transaction.
// An empty plan preserves an existing plan or defaults to standard for a new subscription.
func (d *DB) SaveAuditedAdminSubscription(ctx context.Context, actorID, orgID int64, email string, expiresAt time.Time, plan string, active bool, minutes *int) (string, error) {
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	ownerOrg, owner, err := subscriptionOwnerForEmail(ctx, tx, email)
	if err != nil {
		return "", err
	}
	if ownerOrg != 0 && ownerOrg != orgID {
		return "", ErrBillingOwnershipConflict
	}
	var id, mappedOrg, mappedUser int64
	var storedPlan string
	syncFeatureFlag := plan != ""
	err = tx.QueryRowContext(ctx, `SELECT s.id,COALESCE(bo.owner_org_id,0),COALESCE(bo.owner_user_id,0),COALESCE(s.plan,'standard')
		FROM admin_subscriptions s LEFT JOIN admin_subscription_owners bo ON bo.subscription_id=s.id
		WHERE s.admin_email=? OR bo.owner_user_id=? ORDER BY (bo.owner_user_id=?) DESC LIMIT 1 FOR UPDATE`, email, owner, owner).
		Scan(&id, &mappedOrg, &mappedUser, &storedPlan)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if plan == "" {
			plan = "standard"
		}
		syncFeatureFlag = true
		res, err := tx.ExecContext(ctx, `INSERT INTO admin_subscriptions (admin_email,expires_at,plan,is_active) VALUES (?,?,?,?)`, email, expiresAt, plan, active)
		if err != nil {
			return "", err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	default:
		if mappedUser != 0 && (mappedOrg != ownerOrg || mappedUser != owner) {
			return "", ErrBillingOwnershipConflict
		}
		if plan == "" {
			plan = storedPlan
			_, err = tx.ExecContext(ctx, `UPDATE admin_subscriptions SET expires_at=?,is_active=? WHERE id=?`, expiresAt, active, id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE admin_subscriptions SET expires_at=?,plan=?,is_active=? WHERE id=?`, expiresAt, plan, active, id)
		}
		if err != nil {
			return "", err
		}
	}
	if err := linkSubscriptionOwner(ctx, tx, id, ownerOrg, owner, email); err != nil {
		return "", err
	}
	if minutes != nil {
		if ownerOrg <= 0 || *minutes < 0 || *minutes > 1_000_000 {
			return "", ErrBillingOwnershipConflict
		}
		if _, err := setOrgCreditMinutesTx(ctx, tx, ownerOrg, *minutes, fmt.Sprintf("superadmin-subscription:%d", id), "Superadmin minutes update"); err != nil {
			return "", err
		}
	}
	if syncFeatureFlag {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_feature_flags (email,hide_ai_features) VALUES (?,?)
			ON DUPLICATE KEY UPDATE hide_ai_features=VALUES(hide_ai_features)`, email, plan == "manual"); err != nil {
			return "", err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO superadmin_audit_events (actor_user_id,target_org_id,action) VALUES (?,?,?)`,
		actorID, orgID, fmt.Sprintf("billing.subscription_saved:%d", id))
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return plan, nil
}

// AdminSubscriptionStatus returns the subscription status for a user.
type AdminSubscriptionStatus struct {
	Found     bool      `json:"found"`
	Active    bool      `json:"active"`
	Expired   bool      `json:"expired"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	Plan      string    `json:"plan,omitempty"`
}

// ListAdminSubscriptions orders billing rows consistently across pages.
func (d *DB) ListAdminSubscriptions(search string, limit, offset int) ([]*AdminSubscription, error) {
	query := `
		SELECT s.id, s.admin_email, COALESCE(bo.billing_contact_email,s.admin_email), s.expires_at, COALESCE(s.plan,'standard'), s.is_active, s.created_at, s.updated_at,
			COALESCE(bo.owner_org_id,o.id,0), COALESCE(bo.owner_user_id,u.id,0), bo.subscription_id IS NOT NULL, COALESCE(u.email,''), COALESCE(DATE_FORMAT(u.last_login_at,'%Y-%m-%dT%H:%i:%sZ'),''),
			CASE WHEN u.role='Admin' AND o.id IS NOT NULL THEN
				FLOOR(GREATEST(COALESCE(oc.balance_paise,0),0) /
					CASE WHEN oc.rate_per_min_paise>0 THEN oc.rate_per_min_paise ELSE ? END)
				ELSE 0 END
		FROM admin_subscriptions s
		` + billingOwnerJoin + `
		LEFT JOIN organizations o ON o.id=u.org_id
		LEFT JOIN org_credits oc ON oc.org_id=o.id
		WHERE (?='' OR LOCATE(LOWER(?),LOWER(COALESCE(bo.billing_contact_email,s.admin_email)))>0 OR LOCATE(LOWER(?),LOWER(u.email))>0)
		ORDER BY s.updated_at DESC, s.id DESC
	`
	args := []any{DefaultRatePerMinPaise, search, search, search}
	if limit > 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := d.pool.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var subs []*AdminSubscription
	for rows.Next() {
		s := &AdminSubscription{}
		var expiresAt sql.NullTime
		var createdAt sql.NullTime
		var updatedAt sql.NullTime
		if err := rows.Scan(&s.ID, &s.AdminEmail, &s.BillingContactEmail, &expiresAt, &s.Plan, &s.IsActive, &createdAt, &updatedAt, &s.OrgID, &s.AdminUserID, &s.OwnerLinked, &s.OwnerEmail, &s.LastLoginAt, &s.Minutes); err != nil {
			return nil, err
		}
		if expiresAt.Valid {
			s.ExpiresAt = expiresAt.Time
		}
		if createdAt.Valid {
			s.CreatedAt = createdAt.Time
		}
		if updatedAt.Valid {
			s.UpdatedAt = updatedAt.Time
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

// ValidateAdminSubscription checks whether the given admin email has an active, non-expired subscription.
func (d *DB) ValidateAdminSubscription(email string) (*AdminSubscriptionStatus, error) {
	sub, err := d.GetAdminSubscriptionByEmail(email)
	if err != nil {
		return nil, err
	}
	return statusFromAdminSubscription(sub), nil
}

// ValidateOrgAdminSubscription checks for an active admin subscription owned by
// any Admin user in the same organization.
func (d *DB) ValidateOrgAdminSubscription(orgID int64) (*AdminSubscriptionStatus, error) {
	if orgID <= 0 {
		return &AdminSubscriptionStatus{Found: false}, nil
	}
	row := d.pool.QueryRow(`
		SELECT s.expires_at, COALESCE(s.plan,'standard'), s.is_active
		FROM admin_subscriptions s`+billingOwnerJoin+`
		WHERE u.org_id = ? AND u.role = 'Admin'
		ORDER BY (s.is_active = 1 AND s.expires_at > UTC_TIMESTAMP()) DESC, s.expires_at DESC
		LIMIT 1
	`, orgID)
	sub := &AdminSubscription{}
	var expiresAt sql.NullTime
	err := row.Scan(&expiresAt, &sub.Plan, &sub.IsActive)
	if errors.Is(err, sql.ErrNoRows) {
		return &AdminSubscriptionStatus{Found: false}, nil
	}
	if err != nil {
		return nil, err
	}
	if expiresAt.Valid {
		sub.ExpiresAt = expiresAt.Time
	}
	return statusFromAdminSubscription(sub), nil
}

func statusFromAdminSubscription(sub *AdminSubscription) *AdminSubscriptionStatus {
	if sub == nil {
		return &AdminSubscriptionStatus{Found: false}
	}
	now := time.Now().UTC()
	expired := sub.ExpiresAt.Before(now) || sub.ExpiresAt.Equal(now)
	return &AdminSubscriptionStatus{
		Found:     true,
		Active:    sub.IsActive && !expired,
		Expired:   expired,
		ExpiresAt: sub.ExpiresAt,
		Plan:      sub.Plan,
	}
}
