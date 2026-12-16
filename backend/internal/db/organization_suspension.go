package db

import (
	"context"
	"database/sql"
	"errors"
)

const organizationSuspensionSchema = `CREATE TABLE IF NOT EXISTS organization_suspensions (
	org_id BIGINT PRIMARY KEY,
	suspended_at DATETIME NOT NULL,
	suspended_by BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`

func (d *DB) IsOrganizationSuspended(ctx context.Context, orgID int64) (bool, error) {
	if orgID <= 0 {
		return false, nil
	}
	var suspended bool
	err := d.pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organization_suspensions WHERE org_id=?)`, orgID).Scan(&suspended)
	return suspended, err
}

// SetOrganizationSuspended serializes state changes and commits the audit
// event with the state change. A missing organization is not a valid target.
func (d *DB) SetOrganizationSuspended(ctx context.Context, orgID, actorID int64, suspend bool) (bool, error) {
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id=? FOR UPDATE`, orgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	action := "organization.reactivated"
	var result sql.Result
	if suspend {
		action = "organization.suspended"
		result, err = tx.ExecContext(ctx, `INSERT IGNORE INTO organization_suspensions (org_id,suspended_at,suspended_by) VALUES (?,UTC_TIMESTAMP(),?)`, orgID, actorID)
	} else {
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM organization_retirements WHERE org_id=?)`, orgID).Scan(&pending); err != nil {
			return false, err
		}
		if pending {
			return false, ErrRetirementPending
		}
		result, err = tx.ExecContext(ctx, `DELETE FROM organization_suspensions WHERE org_id=?`, orgID)
	}
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if changed > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO superadmin_audit_events (actor_user_id,target_org_id,action) VALUES (?,?,?)`, actorID, orgID, action); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}
