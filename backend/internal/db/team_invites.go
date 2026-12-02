package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var (
	ErrAdminInviteConflict   = errors.New("email already has an account or another pending invitation")
	ErrAdminInviteCooldown   = errors.New("please wait one minute before resending")
	ErrTeamInviteUnavailable = errors.New("invitation is no longer available")
)

const teamInviteSchema = `CREATE TABLE IF NOT EXISTS team_invites (
	id BIGINT AUTO_INCREMENT PRIMARY KEY,
	token VARCHAR(255) NOT NULL UNIQUE,
	org_id BIGINT NOT NULL,
	email VARCHAR(255) NOT NULL,
	full_name VARCHAR(255) DEFAULT NULL,
	role VARCHAR(50) DEFAULT 'Member',
	invited_by_user_id BIGINT DEFAULT NULL,
	expires_at DATETIME NOT NULL,
	accepted_at DATETIME DEFAULT NULL,
	created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	INDEX idx_team_invites_org_email (org_id,email),
	INDEX idx_team_invites_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`

func (d *DB) IssueSuperAdminTenantInvite(ctx context.Context, orgID, actorID int64, email, name, token string, username ...string) (string, error) {
	tx, err := d.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var org string
	if err := lockSuperAdminOrg(ctx, tx, orgID, &org); err != nil {
		return "", err
	}
	var unavailable, recent, conflict bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM organization_suspensions WHERE org_id=?),
		EXISTS(SELECT 1 FROM team_invites WHERE org_id=? AND email=? AND role='Admin'
			AND accepted_at IS NULL AND created_at > DATE_SUB(NOW(),INTERVAL 1 MINUTE)),
		EXISTS(SELECT 1 FROM users WHERE email=?) OR EXISTS(SELECT 1 FROM team_invites
			WHERE email=? AND (org_id<>? OR role<>'Admin') AND accepted_at IS NULL AND expires_at>NOW())`,
		orgID, orgID, email, email, email, orgID).Scan(&unavailable, &recent, &conflict)
	if err != nil {
		return "", err
	}
	if unavailable {
		return "", ErrOrgState
	}
	if conflict {
		return "", ErrAdminInviteConflict
	}
	if recent {
		return "", ErrAdminInviteCooldown
	}
	if len(username) > 0 {
		if username[0] == "" {
			// Resending without a username returns the pending account to email-only login.
			if _, err := tx.ExecContext(ctx, "DELETE FROM account_usernames WHERE email=?", email); err != nil {
				return "", err
			}
		} else if err := reserveAccountUsername(ctx, tx, email, username[0]); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM team_invites WHERE org_id=? AND email=? AND role='Admin' AND accepted_at IS NULL`, orgID, email); err != nil {
		return "", err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO team_invites (org_id,email,full_name,role,token,invited_by_user_id,expires_at)
		VALUES (?,?,?,'Admin',?,?,DATE_ADD(NOW(),INTERVAL 48 HOUR))`, orgID, email, name, token, actorID)
	if err != nil {
		return "", err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return "", err
	}
	if err := writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("admin.invite_issued:%d", id)); err != nil {
		return "", err
	}
	return org, tx.Commit()
}

// CreateSuperAdminTenantAdmin creates a login without sending an invitation.
// Tenant state, global identity, username and audit writes are checked atomically.
func (d *DB) CreateSuperAdminTenantAdmin(ctx context.Context, orgID, actorID int64, email, name, hash, username string) (int64, error) {
	tx, err := d.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var org string
	if err := lockSuperAdminOrg(ctx, tx, orgID, &org); err != nil {
		return 0, err
	}
	var suspended, conflict bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM organization_suspensions WHERE org_id=?),
		EXISTS(SELECT 1 FROM users WHERE email=?) OR EXISTS(SELECT 1 FROM team_invites
			WHERE email=? AND accepted_at IS NULL AND expires_at>NOW())`, orgID, email, email).Scan(&suspended, &conflict)
	if err != nil {
		return 0, err
	}
	if suspended {
		return 0, ErrOrgState
	}
	if conflict {
		return 0, ErrAdminInviteConflict
	}
	if username != "" {
		if err := reserveAccountUsername(ctx, tx, email, username); err != nil {
			return 0, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, "DELETE FROM account_usernames WHERE email=?", email); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO users (email,password_hash,full_name,role,org_id) VALUES (?,?,?,'Admin',?)`, email, hash, name, orgID)
	if err != nil {
		if isMySQLError(err, 1062) {
			return 0, ErrAdminInviteConflict
		}
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := writeSuperAdminAudit(ctx, tx, actorID, orgID, fmt.Sprintf("admin.created:%d", id)); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// AcceptTeamInvite locks the tenant before claiming the invitation and creating the user.
func (d *DB) AcceptTeamInvite(ctx context.Context, inv *TeamInvite, hash, name string) error {
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var org string
	if err := lockSuperAdminOrg(ctx, tx, inv.OrgID, &org); err != nil {
		if errors.Is(err, ErrOrgNotFound) {
			return ErrTeamInviteUnavailable
		}
		return err
	}
	var suspended bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM organization_suspensions WHERE org_id=?)`, inv.OrgID).Scan(&suspended); err != nil {
		return err
	}
	if suspended {
		return ErrTeamInviteUnavailable
	}
	res, err := tx.ExecContext(ctx, `UPDATE team_invites SET accepted_at=NOW()
		WHERE id=? AND org_id=? AND BINARY token=? AND accepted_at IS NULL AND expires_at>NOW()`, inv.ID, inv.OrgID, inv.Token)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrTeamInviteUnavailable
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (email,password_hash,full_name,role,org_id) VALUES (?,?,?,?,?)`,
		inv.Email, hash, name, inv.Role, inv.OrgID); err != nil {
		return err
	}
	return tx.Commit()
}

// TeamInvite mirrors a row from team_invites — used for the email-link invite
// flow that replaced the older "inviter sets the password directly" UX.
type TeamInvite struct {
	ID              int64
	Token           string
	OrgID           int64
	Email           string
	FullName        string
	Role            string
	InvitedByUserID sql.NullInt64
	ExpiresAt       time.Time
	AcceptedAt      sql.NullTime
	CreatedAt       time.Time
}

// CreateTeamInvite inserts a fresh invite row. Caller generates the token
// (32 bytes of url-safe randomness, same convention as password_reset_tokens).
func (d *DB) CreateTeamInvite(orgID int64, email, fullName, role, token string, invitedBy int64, expiresAt time.Time) (int64, error) {
	res, err := d.pool.Exec(
		`INSERT INTO team_invites (org_id, email, full_name, role, token, invited_by_user_id, expires_at)
		 VALUES (?,?,?,?,?,?,?)`,
		orgID, email, fullName, role, token, invitedBy, expiresAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// GetValidTeamInvite returns the row only when it's unaccepted AND unexpired.
// Returns (nil, nil) on "no such valid invite" so handlers can produce a clean
// 410/400 without distinguishing expired vs accepted vs missing.
func (d *DB) GetValidTeamInvite(token string) (*TeamInvite, error) {
	row := d.pool.QueryRow(
		`SELECT id, token, org_id, email, full_name, role, invited_by_user_id,
		        expires_at, accepted_at, created_at
		 FROM team_invites
		 WHERE token=? AND BINARY token=? AND accepted_at IS NULL AND expires_at > NOW()
		 LIMIT 1`, token, token)
	var t TeamInvite
	err := row.Scan(&t.ID, &t.Token, &t.OrgID, &t.Email, &t.FullName, &t.Role,
		&t.InvitedByUserID, &t.ExpiresAt, &t.AcceptedAt, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// MarkTeamInviteAccepted flips accepted_at=NOW() so the token can never be
// replayed.
func (d *DB) MarkTeamInviteAccepted(id int64) error {
	_, err := d.pool.Exec(`UPDATE team_invites SET accepted_at=NOW() WHERE id=?`, id)
	return err
}

// HasPendingInviteForEmail reports whether an unaccepted, unexpired invite
// exists for (orgID, email). Used to refuse a duplicate invite before sending
// a second email.
func (d *DB) HasPendingInviteForEmail(orgID int64, email string) (bool, error) {
	var n int
	err := d.pool.QueryRow(
		`SELECT COUNT(*) FROM team_invites
		 WHERE org_id=? AND email=? AND accepted_at IS NULL AND expires_at > NOW()`,
		orgID, email).Scan(&n)
	return n > 0, err
}

// PendingInvite is the redacted shape returned to the team list — drops the
// token (only the invitee should ever see that) but exposes who's pending.
type PendingInvite struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	FullName  string    `json:"full_name"`
	Role      string    `json:"role"`
	InvitedBy string    `json:"invited_by"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// ListPendingInvites returns the unaccepted, unexpired invites for an org —
// used by the team-management UI to show who's been invited but hasn't joined
// yet. Joins users so the inviter's name surfaces without an extra round-trip.
func (d *DB) ListPendingInvites(orgID int64) ([]PendingInvite, error) {
	rows, err := d.pool.Query(
		`SELECT i.id, i.email, i.full_name, i.role,
		        COALESCE(u.full_name, u.email, ''),
		        i.expires_at, i.created_at
		 FROM team_invites i
		 LEFT JOIN users u ON u.id = i.invited_by_user_id
		 WHERE i.org_id=? AND i.accepted_at IS NULL AND i.expires_at > NOW()
		 ORDER BY i.created_at DESC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingInvite
	for rows.Next() {
		var p PendingInvite
		if err := rows.Scan(&p.ID, &p.Email, &p.FullName, &p.Role,
			&p.InvitedBy, &p.ExpiresAt, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetTeamInviteToken returns the raw token for a pending invite ID, scoped to
// org so an admin can never resolve another tenant's invite. Used by the
// "Copy invite link" action so the inviter can hand the link off out-of-band
// when SMTP is misconfigured or the invitee never received the email.
func (d *DB) GetTeamInviteToken(id, orgID int64) (string, error) {
	var token string
	err := d.pool.QueryRow(
		`SELECT token FROM team_invites
		 WHERE id=? AND org_id=? AND role<>'Admin' AND accepted_at IS NULL AND expires_at > NOW()
		 LIMIT 1`, id, orgID).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return token, err
}

// DeleteTeamInvite removes a pending invite (Admin cancels before acceptance).
// Scoped to org so an admin in one org can't cancel another org's invite.
func (d *DB) DeleteTeamInvite(id, orgID int64) error {
	ctx := context.Background()
	tx, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var org, email string
	// Use the same tenant lock order as invitation acceptance and resending.
	if err := lockSuperAdminOrg(ctx, tx, orgID, &org); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT email FROM team_invites WHERE id=? AND org_id=? AND accepted_at IS NULL FOR UPDATE`, id, orgID).Scan(&email); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM team_invites WHERE id=? AND org_id=? AND accepted_at IS NULL`, id, orgID); err != nil {
		return err
	}
	if err := releaseStaleUsername(ctx, tx, email, ""); err != nil {
		return err
	}
	return tx.Commit()
}

// GetOrgName returns the organization's display name — used in invite emails
// so the recipient sees "You've been invited to <Org Name>" instead of just
// the inviter's email.
func (d *DB) GetOrgName(orgID int64) (string, error) {
	var name string
	err := d.pool.QueryRow(`SELECT name FROM organizations WHERE id=?`, orgID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}
