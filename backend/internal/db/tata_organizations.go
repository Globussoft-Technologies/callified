package db

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
)

type TataOrganizationOption struct {
	ID              int64    `json:"id"`
	Name            string   `json:"name"`
	AdminEmails     []string `json:"admin_emails"`
	AssignedDIDs    []string `json:"assigned_dids"`
	TataSetupLocked bool     `json:"tata_setup_locked"`
	Assigned        bool     `json:"assigned"`
	Suspended       bool     `json:"suspended"`
	Retiring        bool     `json:"retiring"`
}

// One row per organization. Admin identities are display/search metadata only;
// agents and executives keep their existing administrator-managed access.
func (d *DB) ListTataAssignmentOrganizations(ctx context.Context, search, status string, before int64, limit int) ([]TataOrganizationOption, error) {
	const assigned = `EXISTS(SELECT 1 FROM org_exotel_accounts a WHERE a.is_central=1 AND EXISTS(SELECT 1 FROM tata_account_organizations ta WHERE ta.account_id=a.id AND ta.org_id=o.id AND ta.active=1) AND a.user_id IS NULL AND a.provider IN ('tata','smartflo','tata_tele') AND COALESCE(a.direction,'outbound')='outbound')`
	query := `SELECT o.id,o.name,o.tata_setup_locked,
 COALESCE((SELECT JSON_ARRAYAGG(a.caller_id) FROM org_exotel_accounts a JOIN tata_account_organizations ta ON ta.account_id=a.id AND ta.org_id=o.id AND ta.active=1 WHERE a.is_central=1 AND a.user_id IS NULL AND a.provider IN ('tata','smartflo','tata_tele') AND COALESCE(a.direction,'outbound')='outbound'),JSON_ARRAY()),
 COALESCE((SELECT JSON_ARRAYAGG(u.email) FROM users u WHERE u.org_id=o.id AND u.role IN ('Admin','SuperAdmin') AND COALESCE(u.is_active,1)=1),JSON_ARRAY()),` + assigned + `,
 EXISTS(SELECT 1 FROM organization_suspensions s WHERE s.org_id=o.id),EXISTS(SELECT 1 FROM organization_retirements r WHERE r.org_id=o.id)
 FROM organizations o WHERE (?=0 OR o.id<?) AND (?='' OR LOCATE(LOWER(?),LOWER(o.name))>0 OR CAST(o.id AS CHAR)=? OR EXISTS(
 SELECT 1 FROM users u LEFT JOIN account_usernames n ON n.email COLLATE utf8mb4_unicode_ci=u.email COLLATE utf8mb4_unicode_ci
 WHERE u.org_id=o.id AND u.role IN ('Admin','SuperAdmin') AND (LOCATE(LOWER(?),LOWER(u.email))>0 OR LOCATE(LOWER(?),LOWER(COALESCE(n.username,'')))>0)))`
	args := []any{before, before, search, search, search, search, search}
	if status == "assigned" {
		query += " AND " + assigned
	} else if status == "unassigned" {
		query += " AND NOT " + assigned
	}
	rows, err := d.pool.QueryContext(ctx, query+" ORDER BY o.id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	options := []TataOrganizationOption{}
	for rows.Next() {
		var o TataOrganizationOption
		var emails, dids []byte
		if err := rows.Scan(&o.ID, &o.Name, &o.TataSetupLocked, &dids, &emails, &o.Assigned, &o.Suspended, &o.Retiring); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(emails, &o.AdminEmails); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(dids, &o.AssignedDIDs); err != nil {
			return nil, err
		}
		sort.Strings(o.AssignedDIDs)
		o.AssignedDIDs = slices.Compact(o.AssignedDIDs)
		sort.Strings(o.AdminEmails)
		options = append(options, o)
	}
	return options, rows.Err()
}
