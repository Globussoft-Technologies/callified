package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var ErrUsernameUnavailable = errors.New("username is already assigned")
var usernamePattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{2,31}$`)

func NormalizeUsername(value string) string { return strings.ToLower(strings.TrimSpace(value)) }
func ValidUsername(value string) bool {
	return usernamePattern.MatchString(value)
}

// One global namespace avoids ambiguity when logging in without a tenant ID.
// Email remains the canonical account, session and billing identity.
func (d *DB) EnsureAccountUsernames() error {
	_, err := d.pool.Exec(`CREATE TABLE IF NOT EXISTS account_usernames (
 email VARCHAR(255) NOT NULL PRIMARY KEY,
 username VARCHAR(32) CHARACTER SET ascii COLLATE ascii_general_ci NOT NULL UNIQUE
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`)
	if err != nil {
		return err
	}
	return nil
}

// Release only reservations with neither an account nor a live pending invitation.
// The explicit collation supports databases migrated from the legacy schema.
const staleUsernamePredicate = `NOT EXISTS (SELECT 1 FROM users u
 WHERE u.email COLLATE utf8mb4_unicode_ci=a.email COLLATE utf8mb4_unicode_ci)
 AND NOT EXISTS (SELECT 1 FROM team_invites i
 WHERE i.email COLLATE utf8mb4_unicode_ci=a.email COLLATE utf8mb4_unicode_ci
 AND i.accepted_at IS NULL AND i.expires_at>NOW())`

func releaseStaleUsername(ctx context.Context, tx *sql.Tx, email, username string) error {
	_, err := tx.ExecContext(ctx, `DELETE a FROM account_usernames a
 WHERE (a.email=? OR a.username=?) AND `+staleUsernamePredicate, email, username)
	return err
}

func reserveAccountUsername(ctx context.Context, tx *sql.Tx, email, username string) error {
	if !ValidUsername(username) {
		return fmt.Errorf("username must be 3–32 characters, start with a letter and contain only letters, numbers, dots, underscores or hyphens")
	}
	if err := releaseStaleUsername(ctx, tx, email, username); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO account_usernames (email,username) VALUES (?,?) ON DUPLICATE KEY UPDATE username=IF(email=VALUES(email),VALUES(username),username)`, email, username)
	if err != nil {
		if isMySQLError(err, 1062) {
			return ErrUsernameUnavailable
		}
		return err
	}
	// An insert colliding on the unique username must not silently claim its owner.
	var owner string
	if err = tx.QueryRowContext(ctx, "SELECT email FROM account_usernames WHERE username=? FOR UPDATE", username).Scan(&owner); err != nil {
		return err
	}
	if !strings.EqualFold(owner, email) {
		return ErrUsernameUnavailable
	}
	return nil
}

func (d *DB) GetAccountUsername(user *User) (string, error) {
	var name string
	err := d.pool.QueryRow("SELECT username FROM account_usernames WHERE email=?", user.Email).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

func (d *DB) GetUserByLogin(identifier string) (*User, error) {
	identifier = NormalizeUsername(identifier)
	if strings.Contains(identifier, "@") {
		return d.GetUserByEmail(identifier)
	}
	var email string
	err := d.pool.QueryRow("SELECT email FROM account_usernames WHERE username=?", identifier).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d.GetUserByEmail(email)
}
