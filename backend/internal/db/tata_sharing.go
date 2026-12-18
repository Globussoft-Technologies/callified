package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
)

var ErrTataAccountAssigned = errors.New("unselect this number from all organizations before deleting it")
var ErrTataAssignmentsChanged = errors.New("assignments changed; close this dialog and reopen it before applying")
var ErrTataInvalidAccounts = errors.New("choose valid central outgoing Tata accounts without duplicates")

const tataAssignmentSchema = `CREATE TABLE IF NOT EXISTS tata_account_organizations (
 account_id BIGINT NOT NULL, org_id BIGINT NOT NULL,
 assignment_version BIGINT NOT NULL DEFAULT 1, active TINYINT(1) NOT NULL DEFAULT 1,
 updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
 PRIMARY KEY(org_id,account_id), INDEX idx_tata_account_active(account_id,active)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`

// Tenant-owned accounts retain their existing ownership. Shared central accounts
// are available only through an active, explicit organization grant.
const orgProviderScopeSQL = `((is_central=0 AND org_id=?) OR (is_central=1 AND EXISTS(SELECT 1 FROM tata_account_organizations ta WHERE ta.account_id=org_exotel_accounts.id AND ta.org_id=? AND ta.active=1)))`

func (d *DB) EnsureTataSharing() error {
	if _, err := d.pool.Exec(tataAssignmentSchema); err != nil {
		return err
	}
	tx, err := d.pool.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Preserve legacy exclusive assignments and their ticket versions once. Clearing
	// the central owner in the same transaction prevents revoked grants resurrecting.
	if _, err = tx.Exec(`INSERT IGNORE INTO tata_account_organizations(account_id,org_id,assignment_version,active) SELECT id,org_id,assignment_version,1 FROM org_exotel_accounts WHERE is_central=1 AND org_id>0 AND user_id IS NULL AND provider IN ('tata','smartflo','tata_tele') AND COALESCE(direction,'outbound')='outbound'`); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE org_exotel_accounts SET org_id=0 WHERE is_central=1 AND org_id>0 AND user_id IS NULL AND provider IN ('tata','smartflo','tata_tele') AND COALESCE(direction,'outbound')='outbound'`); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) hydrateSharedAccount(a *OrgExotelAccount, orgID int64) error {
	if !a.IsCentral {
		return nil
	}
	if err := d.pool.QueryRow(`SELECT assignment_version FROM tata_account_organizations WHERE account_id=? AND org_id=? AND active=1`, a.ID, orgID).Scan(&a.AssignmentVersion); err != nil {
		return err
	}
	a.OrgID = orgID
	return nil
}

func (d *DB) loadTataAssignedOrganizations(a *OrgExotelAccount) error {
	rows, err := d.pool.Query(`SELECT org_id FROM tata_account_organizations WHERE account_id=? AND active=1 ORDER BY org_id`, a.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	a.AssignedOrgIDs = []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		a.AssignedOrgIDs = append(a.AssignedOrgIDs, id)
	}
	return rows.Err()
}

type TataAccountChoice struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	CallerID string `json:"caller_id"`
	Assigned bool   `json:"assigned"`
}

func (d *DB) TataOrganizationAccountChoices(ctx context.Context, orgID int64) ([]TataAccountChoice, error) {
	var id int64
	if err := d.pool.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id=?`, orgID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTataAccountUnavailable
		}
		return nil, err
	}
	rows, err := d.pool.QueryContext(ctx, `SELECT a.id,a.name,a.caller_id,EXISTS(SELECT 1 FROM tata_account_organizations ta WHERE ta.account_id=a.id AND ta.org_id=? AND ta.active=1) FROM org_exotel_accounts a WHERE a.is_central=1 AND a.user_id IS NULL AND a.provider IN ('tata','smartflo','tata_tele') AND COALESCE(a.direction,'outbound')='outbound' ORDER BY a.id`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	choices := []TataAccountChoice{}
	for rows.Next() {
		var a TataAccountChoice
		if err := rows.Scan(&a.ID, &a.Name, &a.CallerID, &a.Assigned); err != nil {
			return nil, err
		}
		choices = append(choices, a)
	}
	return choices, rows.Err()
}

func normalizedTataIDs(ids []int64) ([]int64, error) {
	if len(ids) > 500 {
		return nil, ErrTataInvalidAccounts
	}
	out := slices.Clone(ids)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	for i, id := range out {
		if id <= 0 || (i > 0 && out[i-1] == id) {
			return nil, ErrTataInvalidAccounts
		}
	}
	return out, nil
}

// Replace this organization's selection atomically. No other organization's
// membership, user permissions, campaigns, or stream versions are modified.
func (d *DB) SetTataOrganizationAccounts(ctx context.Context, actorID, orgID int64, selected, expected []int64) error {
	selected, err := normalizedTataIDs(selected)
	if err != nil {
		return err
	}
	expected, err = normalizedTataIDs(expected)
	if err != nil {
		return err
	}
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id=? AND NOT EXISTS(SELECT 1 FROM organization_suspensions WHERE org_id=organizations.id) AND NOT EXISTS(SELECT 1 FROM organization_retirements WHERE org_id=organizations.id) FOR UPDATE`, orgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTataAccountUnavailable
	}
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM org_exotel_accounts WHERE is_central=1 AND user_id IS NULL AND provider IN ('tata','smartflo','tata_tele') AND COALESCE(direction,'outbound')='outbound' ORDER BY id FOR UPDATE`)
	if err != nil {
		return err
	}
	valid := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		valid[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range selected {
		if !valid[id] {
			return ErrTataInvalidAccounts
		}
	}
	rows, err = tx.QueryContext(ctx, `SELECT account_id FROM tata_account_organizations WHERE org_id=? AND active=1 ORDER BY account_id FOR UPDATE`, orgID)
	if err != nil {
		return err
	}
	current := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		current = append(current, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !slices.Equal(current, expected) {
		return ErrTataAssignmentsChanged
	}
	for _, accountID := range current {
		if slices.Contains(selected, accountID) {
			continue
		}
		if _, err = tx.ExecContext(ctx, `UPDATE tata_account_organizations SET active=0,assignment_version=assignment_version+1 WHERE account_id=? AND org_id=? AND active=1`, accountID, orgID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE g FROM user_allowed_exotel_accounts g JOIN users u ON u.id=g.user_id WHERE g.exotel_account_id=? AND u.org_id=?`, accountID, orgID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE campaigns SET exotel_account_id=NULL WHERE exotel_account_id=? AND org_id=?`, accountID, orgID); err != nil {
			return err
		}
		if err = writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("tata.account_unassigned:%d", accountID)); err != nil {
			return err
		}
	}
	for _, accountID := range selected {
		if slices.Contains(current, accountID) {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO tata_account_organizations(account_id,org_id,assignment_version,active) VALUES (?,?,1,1) ON DUPLICATE KEY UPDATE active=1,assignment_version=assignment_version+1`, accountID, orgID); err != nil {
			return err
		}
		if err = writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("tata.account_assigned:%d", accountID)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
