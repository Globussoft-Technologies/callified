package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

var ErrTataAccountUnavailable = errors.New("Tata account or active target organization not found")

func (d *DB) CanUseProviderAccount(ctx context.Context, accountID, orgID, userID int64) (bool, error) {
	var allowed bool
	err := d.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM org_exotel_accounts a JOIN users u ON u.org_id=? AND u.id=? WHERE a.id=? AND ((a.is_central=0 AND a.org_id=u.org_id) OR (a.is_central=1 AND EXISTS(SELECT 1 FROM tata_account_organizations ta WHERE ta.account_id=a.id AND ta.org_id=u.org_id AND ta.active=1))) AND u.is_active=1 AND (a.user_id=u.id OR (a.user_id IS NULL AND (u.role IN ('Admin','SuperAdmin') OR EXISTS(SELECT 1 FROM user_allowed_exotel_accounts g WHERE g.user_id=u.id AND g.exotel_account_id=a.id)))))`, orgID, userID, accountID).Scan(&allowed)
	return allowed, err
}

// Called only after the dialer has recovered the account ID from the call's
// server-owned Redis record, so an existing call can hang up after reassignment.
func (d *DB) GetCentralTataCallCreds(accountID int64) (ExotelCreds, error) {
	a, err := d.GetCentralTataAccount(accountID)
	return accountToCreds(a), err
}

func (d *DB) EnsureTataManagement() error {
	if _, err := d.pool.Exec(`ALTER TABLE org_exotel_accounts ADD COLUMN is_central TINYINT(1) NOT NULL DEFAULT 0`); err != nil && !strings.Contains(err.Error(), "Duplicate column name") {
		return err
	}
	if _, err := d.pool.Exec(`ALTER TABLE org_exotel_accounts ADD COLUMN assignment_version BIGINT NOT NULL DEFAULT 0`); err != nil && !strings.Contains(err.Error(), "Duplicate column name") {
		return err
	}
	if _, err := d.pool.Exec(`ALTER TABLE organizations ADD COLUMN tata_setup_locked TINYINT(1) NOT NULL DEFAULT 1`); err != nil && !strings.Contains(err.Error(), "Duplicate column name") {
		return err
	}
	return d.EnsureTataSharing()
}

func (d *DB) CanManageTataAccounts(userID, orgID int64) (bool, error) {
	var allowed bool
	err := d.pool.QueryRow(`SELECT EXISTS(SELECT 1 FROM users u JOIN organizations o ON o.id=u.org_id WHERE u.id=? AND u.org_id=? AND u.role='Admin' AND u.is_active=1 AND o.tata_setup_locked=0)`, userID, orgID).Scan(&allowed)
	return allowed, err
}

func (d *DB) SetTataSetupLocked(ctx context.Context, actorID, orgID int64, locked bool) error {
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current bool
	err = tx.QueryRowContext(ctx, `SELECT tata_setup_locked FROM organizations WHERE id=? FOR UPDATE`, orgID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTataAccountUnavailable
	}
	if err != nil {
		return err
	}
	if current == locked {
		return tx.Commit()
	}
	if _, err = tx.ExecContext(ctx, `UPDATE organizations SET tata_setup_locked=? WHERE id=?`, locked, orgID); err != nil {
		return err
	}
	if err = writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("tata.setup_locked:%t", locked)); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) ListCentralTataAccounts() ([]OrgExotelAccount, error) {
	rows, err := d.pool.Query(`SELECT ` + orgExotelAccountSelectColumns() + ` FROM org_exotel_accounts WHERE is_central=1 AND provider IN ('tata','smartflo','tata_tele') AND COALESCE(direction,'outbound')='outbound' AND user_id IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := []OrgExotelAccount{}
	for rows.Next() {
		var a OrgExotelAccount
		if err := scanOrgExotelAccount(rows, &a); err != nil {
			return nil, err
		}
		accounts = append(accounts, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range accounts {
		if err := d.loadTataAssignedOrganizations(&accounts[i]); err != nil {
			return nil, err
		}
	}
	return accounts, nil
}

func (d *DB) GetCentralTataAccount(id int64) (*OrgExotelAccount, error) {
	a := &OrgExotelAccount{}
	err := scanOrgExotelAccount(d.pool.QueryRow(`SELECT `+orgExotelAccountSelectColumns()+` FROM org_exotel_accounts WHERE id=? AND is_central=1 AND user_id IS NULL AND provider IN ('tata','smartflo','tata_tele') AND COALESCE(direction,'outbound')='outbound'`, id), a)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := d.loadTataAssignedOrganizations(a); err != nil {
		return nil, err
	}
	return a, nil
}

func (d *DB) TataAccountBelongsToOrg(ctx context.Context, accountID, orgID, version int64) (bool, error) {
	var ok bool
	err := d.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM org_exotel_accounts a WHERE a.id=? AND a.user_id IS NULL AND a.provider IN ('tata','smartflo','tata_tele') AND COALESCE(a.direction,'outbound')='outbound' AND ((a.is_central=0 AND a.org_id=? AND a.assignment_version=?) OR (a.is_central=1 AND EXISTS(SELECT 1 FROM tata_account_organizations ta WHERE ta.account_id=a.id AND ta.org_id=? AND ta.active=1 AND ta.assignment_version=?))))`, accountID, orgID, version, orgID, version).Scan(&ok)
	return ok, err
}
