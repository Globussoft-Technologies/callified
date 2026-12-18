package db

import (
	"context"
	"database/sql"
	"errors"
)

type SuperAdminOrganization struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Members      int64  `json:"members"`
	ActiveAdmins int64  `json:"active_admins"`
	BalancePaise int64  `json:"balance_paise"`
	LastLoginAt  string `json:"last_login_at,omitempty"`
	Suspended    bool   `json:"suspended"`
	Retiring     bool   `json:"retiring"`
}

func (d *DB) ListSuperAdminOrganizations(ctx context.Context, search string, before int64, limit int) ([]SuperAdminOrganization, error) {
	rows, err := d.pool.QueryContext(ctx, `
		SELECT o.id, o.name, COALESCE(oc.balance_paise,0),
			(SELECT COUNT(*) FROM users u WHERE u.org_id=o.id),
			(SELECT COUNT(*) FROM users u WHERE u.org_id=o.id AND u.is_active=1 AND u.role='Admin'),
			COALESCE((SELECT DATE_FORMAT(MAX(u.last_login_at),'%Y-%m-%dT%H:%i:%sZ') FROM users u WHERE u.org_id=o.id),''),
			EXISTS (SELECT 1 FROM organization_suspensions os WHERE os.org_id=o.id),
			EXISTS (SELECT 1 FROM organization_retirements r WHERE r.org_id=o.id)
		FROM organizations o LEFT JOIN org_credits oc ON oc.org_id=o.id
		WHERE (?=0 OR o.id<?) AND (?='' OR LOCATE(LOWER(?),LOWER(o.name))>0 OR CAST(o.id AS CHAR)=?
			OR EXISTS (SELECT 1 FROM users u WHERE u.org_id=o.id AND LOCATE(LOWER(?),LOWER(u.email))>0))
		ORDER BY o.id DESC LIMIT ?`, before, before, search, search, search, search, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SuperAdminOrganization, 0, limit)
	for rows.Next() {
		var o SuperAdminOrganization
		if err := rows.Scan(&o.ID, &o.Name, &o.BalancePaise, &o.Members, &o.ActiveAdmins, &o.LastLoginAt, &o.Suspended, &o.Retiring); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

type SuperAdminOrgProfile struct {
	OrganizationDeletionPreview
	BalancePaise          int64  `json:"balance_paise"`
	ProviderAccounts      int64  `json:"provider_accounts"`
	RetirementReason      string `json:"retirement_reason,omitempty"`
	RetirementRequestedAt string `json:"retirement_requested_at,omitempty"`
}

func (d *DB) GetSuperAdminOrgProfile(ctx context.Context, id int64) (*SuperAdminOrgProfile, error) {
	p := SuperAdminOrgProfile{}
	base, err := d.PreviewOrganizationDeletion(ctx, id)
	if err != nil {
		return nil, err
	}
	if base == nil {
		return nil, ErrOrgNotFound
	}
	p.OrganizationDeletionPreview = *base
	err = d.pool.QueryRowContext(ctx, `SELECT COALESCE(c.balance_paise,0),
		(SELECT COUNT(*) FROM org_exotel_accounts a WHERE (a.is_central=0 AND a.org_id=o.id) OR (a.is_central=1 AND EXISTS(SELECT 1 FROM tata_account_organizations ta WHERE ta.account_id=a.id AND ta.org_id=o.id AND ta.active=1))),COALESCE(r.reason,''),
		COALESCE(DATE_FORMAT(r.requested_at,'%Y-%m-%dT%H:%i:%sZ'),'')
		FROM organizations o LEFT JOIN org_credits c ON c.org_id=o.id
		LEFT JOIN organization_retirements r ON r.org_id=o.id WHERE o.id=?`, id).
		Scan(&p.BalancePaise, &p.ProviderAccounts, &p.RetirementReason, &p.RetirementRequestedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrgNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

type OrganizationDeletionPreview struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Members       int64  `json:"members"`
	Subscriptions int64  `json:"subscriptions"`
	Leads         int64  `json:"leads"`
	Campaigns     int64  `json:"campaigns"`
	Transcripts   int64  `json:"transcripts"`
}

func (d *DB) PreviewOrganizationDeletion(ctx context.Context, id int64) (*OrganizationDeletionPreview, error) {
	p := OrganizationDeletionPreview{ID: id}
	err := d.pool.QueryRowContext(ctx, `
		SELECT o.name,
			(SELECT COUNT(*) FROM users u WHERE u.org_id=o.id),
			(SELECT COUNT(*) FROM admin_subscriptions s`+billingOwnerJoin+`WHERE COALESCE(bo.owner_org_id,u.org_id)=o.id),
			(SELECT COUNT(*) FROM leads l WHERE l.org_id=o.id),
			(SELECT COUNT(*) FROM campaigns c WHERE c.org_id=o.id),
			(SELECT COUNT(*) FROM call_transcripts t WHERE t.org_id=o.id)
		FROM organizations o WHERE o.id=?`, id).
		Scan(&p.Name, &p.Members, &p.Subscriptions, &p.Leads, &p.Campaigns, &p.Transcripts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

const superAdminAuditSchema = `CREATE TABLE IF NOT EXISTS superadmin_audit_events (
	id BIGINT AUTO_INCREMENT PRIMARY KEY,
	actor_user_id BIGINT NOT NULL,
	target_org_id BIGINT NOT NULL,
	action VARCHAR(64) NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	INDEX idx_superadmin_audit_org (target_org_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`

func (d *DB) RecordOrganizationDeletionPreview(ctx context.Context, actorID, orgID int64) error {
	_, err := d.pool.ExecContext(ctx, `INSERT INTO superadmin_audit_events (actor_user_id,target_org_id,action) VALUES (?,?,'organization.deletion_preview')`, actorID, orgID)
	return err
}
