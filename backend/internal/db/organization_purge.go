package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrPurgeApproval      = errors.New("a different operator must approve after the 24-hour retirement window")
	ErrPurgeDataRemaining = errors.New("the organization still has stored records; automatic deletion is blocked")
)

func quoteMySQLIdentifier(value string) string {
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}

// PurgeEmptyRetiredOrganization deletes only the organization row. The
// suspension tombstone and retirement/audit records survive for late callbacks.
func (d *DB) PurgeEmptyRetiredOrganization(ctx context.Context, orgID, actorID int64, expectedName string) error {
	tx, err := d.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name string
	if err := lockSuperAdminOrg(ctx, tx, orgID, &name); err != nil {
		return err
	}
	if expectedName != name {
		return ErrOrgNameMismatch
	}
	var requestedBy int64
	var drained, suspended bool
	err = tx.QueryRowContext(ctx, `SELECT requested_by,requested_at<=DATE_SUB(UTC_TIMESTAMP(),INTERVAL 24 HOUR),
		EXISTS(SELECT 1 FROM organization_suspensions WHERE org_id=?)
		FROM organization_retirements WHERE org_id=? FOR UPDATE`, orgID, orgID).Scan(&requestedBy, &drained, &suspended)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOrgState
	}
	if err != nil {
		return err
	}
	if !suspended {
		return ErrOrgState
	}
	if requestedBy == actorID || !drained {
		return ErrPurgeApproval
	}
	if err := verifyEmptyOrganization(ctx, tx, orgID); err != nil {
		return err
	}
	if err := writeSuperAdminAudit(ctx, tx, actorID, orgID, "organization.permanently_deleted"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM organizations WHERE id=?`, orgID); err != nil {
		return err
	}
	// Refuse schemas where a foreign key would remove our tombstone.
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM organization_suspensions
		WHERE org_id=?) AND EXISTS(SELECT 1 FROM organization_retirements WHERE org_id=?)
		AND EXISTS(SELECT 1 FROM superadmin_audit_events WHERE target_org_id=? AND action='organization.permanently_deleted')`, orgID, orgID, orgID).Scan(&suspended); err != nil {
		return err
	}
	if !suspended {
		return ErrOrgState
	}
	return tx.Commit()
}

func verifyEmptyOrganization(ctx context.Context, tx *sql.Tx, orgID int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT c.TABLE_NAME,c.COLUMN_NAME
		FROM information_schema.COLUMNS c JOIN information_schema.TABLES t
		  ON t.TABLE_SCHEMA=c.TABLE_SCHEMA AND t.TABLE_NAME=c.TABLE_NAME
		WHERE c.TABLE_SCHEMA=DATABASE() AND t.TABLE_TYPE='BASE TABLE'
		  AND c.COLUMN_NAME IN ('org_id','organization_id','tenant_id','owner_org_id')
		  AND c.TABLE_NAME NOT IN ('organization_suspensions','organization_retirements')
		UNION SELECT TABLE_NAME,COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE
		WHERE TABLE_SCHEMA=DATABASE() AND REFERENCED_TABLE_SCHEMA=DATABASE()
		  AND REFERENCED_TABLE_NAME='organizations' AND REFERENCED_COLUMN_NAME='id'
		  AND TABLE_NAME NOT IN ('organization_suspensions','organization_retirements')`)
	if err != nil {
		return err
	}
	type ref struct{ table, col string }
	var refs []ref
	seenUsers := false
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.table, &r.col); err != nil {
			rows.Close()
			return err
		}
		refs = append(refs, r)
		if r.table == "users" && r.col == "org_id" {
			seenUsers = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !seenUsers {
		return fmt.Errorf("tenant inventory could not verify users.org_id")
	}
	for _, r := range refs {
		var exists bool
		query := "SELECT EXISTS(SELECT 1 FROM " + quoteMySQLIdentifier(r.table) + " WHERE " + quoteMySQLIdentifier(r.col) + "=?)"
		if err := tx.QueryRowContext(ctx, query, orgID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%w (%s)", ErrPurgeDataRemaining, r.table)
		}
	}
	return nil
}
