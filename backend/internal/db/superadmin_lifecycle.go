package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var (
	ErrOrgNotFound       = errors.New("organization not found")
	ErrOrgState          = errors.New("organization state changed; refresh and try again")
	ErrOrgNameMismatch   = errors.New("organization name does not match")
	ErrRetirementPending = errors.New("cancel the retirement request before reactivating")
)

const organizationRetirementSchema = `CREATE TABLE IF NOT EXISTS organization_retirements (
	org_id BIGINT PRIMARY KEY,
	requested_by BIGINT NOT NULL,
	requested_at DATETIME NOT NULL,
	reason VARCHAR(500) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`

type SuperAdminAuditEvent struct {
	ID         int64  `json:"id"`
	ActorID    int64  `json:"actor_id"`
	OrgID      int64  `json:"org_id"`
	ActorEmail string `json:"actor_email"`
	OrgName    string `json:"org_name"`
	Action     string `json:"action"`
	CreatedAt  string `json:"created_at"`
}

func (d *DB) ListSuperAdminAudit(ctx context.Context, orgID, before int64, category string, limit int) ([]SuperAdminAuditEvent, error) {
	query := `SELECT a.id,a.actor_user_id,a.target_org_id,COALESCE(u.email,''),COALESCE(o.name,''),a.action,
		UNIX_TIMESTAMP(a.created_at)
		FROM superadmin_audit_events a LEFT JOIN users u ON u.id=a.actor_user_id
		LEFT JOIN organizations o ON o.id=a.target_org_id WHERE 1=1`
	var args []any
	if orgID > 0 {
		query += " AND a.target_org_id=?"
		args = append(args, orgID)
	}
	if before > 0 {
		query += " AND a.id<?"
		args = append(args, before)
	}
	if category != "" {
		query += " AND a.action LIKE ?"
		args = append(args, category+".%")
	}
	rows, err := d.pool.QueryContext(ctx, query+" ORDER BY a.id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]SuperAdminAuditEvent, 0, limit)
	for rows.Next() {
		var event SuperAdminAuditEvent
		var createdAt int64
		if err := rows.Scan(&event.ID, &event.ActorID, &event.OrgID, &event.ActorEmail, &event.OrgName, &event.Action, &createdAt); err != nil {
			return nil, err
		}
		event.CreatedAt = time.Unix(createdAt, 0).UTC().Format(time.RFC3339)
		events = append(events, event)
	}
	return events, rows.Err()
}

func (d *DB) SaveSuperAdminOrganization(ctx context.Context, id, actorID int64, name string) (int64, error) {
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	action := "organization.renamed"
	if id == 0 {
		action = "organization.created"
		res, err := tx.ExecContext(ctx, `INSERT INTO organizations (name,system_prompt_mode) VALUES (?,'extend')`, name)
		if err != nil {
			return 0, err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return 0, err
		}
	} else {
		var old string
		if err := lockSuperAdminOrg(ctx, tx, id, &old); err != nil {
			return 0, err
		}
		if old == name {
			return id, nil
		}
		var retiring bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM organization_retirements WHERE org_id=?)`, id).Scan(&retiring); err != nil {
			return 0, err
		}
		if retiring {
			return 0, ErrRetirementPending
		}
		if _, err := tx.ExecContext(ctx, `UPDATE organizations SET name=? WHERE id=?`, name, id); err != nil {
			return 0, err
		}
	}
	if err := writeSuperAdminAudit(ctx, tx, actorID, id, action); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func lockSuperAdminOrg(ctx context.Context, tx *sql.Tx, id int64, name *string) error {
	err := tx.QueryRowContext(ctx, `SELECT name FROM organizations WHERE id=? FOR UPDATE`, id).Scan(name)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOrgNotFound
	}
	return err
}

func writeSuperAdminAudit(ctx context.Context, tx *sql.Tx, actorID, orgID int64, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO superadmin_audit_events (actor_user_id,target_org_id,action) VALUES (?,?,?)`, actorID, orgID, action)
	return err
}

// Request or cancel retirement without deleting data. Cancel leaves the tenant suspended.
func (d *DB) SetOrganizationRetirement(ctx context.Context, orgID, actorID int64, expectedName, reason string, request bool) error {
	tx, err := d.pool.BeginTx(ctx, nil)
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
	action := "organization.retirement_cancelled"
	if request {
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM organization_retirements WHERE org_id=?)`, orgID).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return ErrOrgState
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO organization_retirements (org_id,requested_by,requested_at,reason)
			VALUES (?,?,UTC_TIMESTAMP(),?)`, orgID, actorID, reason); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO organization_suspensions (org_id,suspended_at,suspended_by)
			VALUES (?,UTC_TIMESTAMP(),?) ON DUPLICATE KEY UPDATE org_id=organization_suspensions.org_id`, orgID, actorID); err != nil {
			return err
		}
		action = "organization.retirement_requested"
	} else {
		res, err := tx.ExecContext(ctx, `DELETE FROM organization_retirements WHERE org_id=?`, orgID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrOrgState
		}
	}
	if err := writeSuperAdminAudit(ctx, tx, actorID, orgID, action); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) RenameSuperAdminTenantAdmin(ctx context.Context, orgID, userID, actorID int64, protectedEmail, name string) error {
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var org string
	if err := lockSuperAdminOrg(ctx, tx, orgID, &org); err != nil {
		return err
	}
	var protected bool
	err = tx.QueryRowContext(ctx, `SELECT LOWER(email)=LOWER(?) FROM users WHERE id=? AND org_id=? AND role='Admin' FOR UPDATE`,
		protectedEmail, userID, orgID).Scan(&protected)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAdminAccessNotFound
	}
	if err != nil {
		return err
	}
	if protected || userID == actorID {
		return ErrAdminAccessProtected
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET full_name=? WHERE id=? AND org_id=?`, name, userID, orgID); err != nil {
		return err
	}
	if err := writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("admin.name_updated:%d", userID)); err != nil {
		return err
	}
	return tx.Commit()
}
