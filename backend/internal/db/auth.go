package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// User mirrors the users table row.
type User struct {
	Username       string `json:"username"`
	ID             int64  `json:"id"`
	OrgID          int64  `json:"org_id"`
	Email          string `json:"email"`
	PasswordHash   string `json:"-"`
	FullName       string `json:"full_name"`
	Role           string `json:"role"`
	ManagerID      *int64 `json:"manager_id,omitempty"`
	IsActive       bool   `json:"is_active"`
	CreatedAt      string `json:"created_at,omitempty"`
	LastLoginAt    string `json:"last_login_at,omitempty"`
	SessionVersion int64  `json:"-"`
}

// GetUserByEmail fetches a user by email. Returns nil, nil when not found.
func (d *DB) GetUserByEmail(email string) (*User, error) {
	row := d.pool.QueryRow(
		`SELECT id, COALESCE(org_id,0), email, password_hash, COALESCE(full_name,''), COALESCE(role,'Admin'),
		        manager_id, COALESCE(is_active,1),
		        COALESCE(DATE_FORMAT(last_login_at, '%Y-%m-%dT%H:%i:%sZ'), ''),
		        COALESCE((SELECT version FROM user_session_versions WHERE user_id=users.id),0)
		 FROM users WHERE email = ?`, email)
	u := &User{}
	var managerID sql.NullInt64
	err := row.Scan(&u.ID, &u.OrgID, &u.Email, &u.PasswordHash, &u.FullName, &u.Role, &managerID, &u.IsActive, &u.LastLoginAt, &u.SessionVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if managerID.Valid {
		u.ManagerID = &managerID.Int64
	}
	return u, nil
}

// CreateUser inserts a new user and returns its ID.
func (d *DB) CreateUser(email, passwordHash, fullName, role string, orgID int64) (int64, error) {
	tx, err := d.pool.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := releaseStaleUsername(context.Background(), tx, email, ""); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`INSERT INTO users (email, password_hash, full_name, role, org_id) VALUES (?,?,?,?,?)`, email, passwordHash, fullName, role, nullInt64(orgID))
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// GetTeamMembers returns all users belonging to the given org.
func (d *DB) GetTeamMembers(orgID int64) ([]User, error) {
	rows, err := d.pool.Query(
		`SELECT id, COALESCE(org_id,0), email, '', COALESCE(full_name,''), COALESCE(role,'Member'),
		        manager_id, COALESCE(is_active,1),
		        COALESCE(DATE_FORMAT(created_at, '%Y-%m-%dT%H:%i:%sZ'), ''),
		        COALESCE(DATE_FORMAT(last_login_at, '%Y-%m-%dT%H:%i:%sZ'), ''),
 COALESCE((SELECT a.username FROM account_usernames a WHERE a.email COLLATE utf8mb4_unicode_ci=users.email COLLATE utf8mb4_unicode_ci),'')
		 FROM users WHERE org_id=? ORDER BY id ASC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanUsers(rows)
}

// CreateUserWithRole creates a user already assigned to an org (team invite flow).
func (d *DB) CreateUserWithRole(email, passwordHash, fullName, role string, orgID int64) (int64, error) {
	return d.CreateUser(email, passwordHash, fullName, role, orgID)
}

// UpdateUserRole changes the role column for a user.
func (d *DB) UpdateUserRole(userID int64, role string) error {
	_, err := d.pool.Exec(`UPDATE users SET role=? WHERE id=?`, role, userID)
	return err
}

func (d *DB) UpdateUserRoleAndOrg(userID int64, role string, orgID int64) error {
	_, err := d.pool.Exec(`UPDATE users SET role=?, org_id=? WHERE id=?`, role, orgID, userID)
	return err
}

// EnsureUserLoginColumns adds login activity tracking for existing databases.
func (d *DB) EnsureUserLoginColumns() error {
	return ensureUserLoginColumns(d.pool)
}

func ensureUserLoginColumns(exec schemaExecutor) error {
	if _, err := exec.Exec(`ALTER TABLE users ADD COLUMN last_login_at DATETIME DEFAULT NULL`); err != nil && !isMySQLError(err, 1060) {
		return fmt.Errorf("add users.last_login_at: %w", err)
	}
	return nil
}

// RecordUserLogin records a completed login using the database's UTC clock.
func (d *DB) RecordUserLogin(userID int64) error {
	return recordUserLogin(d.pool, userID)
}

func recordUserLogin(exec schemaExecutor, userID int64) error {
	if _, err := exec.Exec(`UPDATE users SET last_login_at=UTC_TIMESTAMP() WHERE id=?`, userID); err != nil {
		return fmt.Errorf("record user login: %w", err)
	}
	return nil
}

// DeleteUser removes a user scoped to an org (prevents cross-org deletion).
func (d *DB) DeleteUser(userID, orgID int64) error {
	tx, err := d.pool.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var email string
	if err := tx.QueryRow(`SELECT email FROM users WHERE id=? AND org_id=? FOR UPDATE`, userID, orgID).Scan(&email); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if _, err := tx.Exec(`DELETE FROM account_usernames WHERE email=?`, email); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM users WHERE id=? AND org_id=?`, userID, orgID); err != nil {
		return err
	}
	return tx.Commit()
}

// CountAdminsInOrg returns the number of users with role="Admin" in the given
// org. Used by the team-delete handler to refuse removing the last remaining
// admin (which would lock the org out). Issue #54.
func (d *DB) CountAdminsInOrg(orgID int64) (int, error) {
	var n int
	err := d.pool.QueryRow(`SELECT COUNT(*) FROM users WHERE org_id=? AND role='Admin'`, orgID).Scan(&n)
	return n, err
}

// GetUserByIDInOrg fetches a user constrained to the given org. Returns nil
// when not found (or in a different org). Used by the team-delete handler to
// look up the target's role before deciding whether removal is safe.
func (d *DB) GetUserByIDInOrg(userID, orgID int64) (*User, error) {
	return d.GetUserByIDInOrgWithRole(userID, orgID)
}

// HashPassword returns a bcrypt hash of the plain-text password.
// Compatible with Python passlib's bcrypt scheme.
func HashPassword(plain string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	return string(b), err
}

// CheckPassword verifies a plain-text password against a bcrypt hash.
func CheckPassword(plain, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// Organization is a minimal org row (used during auth).
type OrgRow struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// GetOrganization fetches org name by id. Returns nil when not found.
func (d *DB) GetOrganization(orgID int64) (*OrgRow, error) {
	row := d.pool.QueryRow(`SELECT id, name FROM organizations WHERE id = ?`, orgID)
	o := &OrgRow{}
	err := row.Scan(&o.ID, &o.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return o, err
}

// CreateOrganization inserts a new org and returns its ID.
func (d *DB) CreateOrganization(name string) (int64, error) {
	res, err := d.pool.Exec(`INSERT INTO organizations (name, system_prompt_mode) VALUES (?, 'extend')`, name)
	if err != nil {
		return 0, fmt.Errorf("CreateOrganization: %w", err)
	}
	return res.LastInsertId()
}
