// Package db provides a MySQL data layer for the Callified REST API.
// All functions mirror the query semantics of database.py.
package db

import (
	"database/sql"
	"fmt"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// DB wraps *sql.DB and provides all query methods.
type DB struct {
	pool *sql.DB
}

// New opens a MySQL connection pool from the given DSN and verifies connectivity.
// DSN format: "user:password@tcp(host:3306)/dbname?parseTime=true"
func New(dsn string) (*DB, error) {
	pool, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("db.New: open: %w", err)
	}
	pool.SetMaxOpenConns(25)
	pool.SetMaxIdleConns(10)
	pool.SetConnMaxLifetime(5 * time.Minute)
	if err := pool.Ping(); err != nil {
		return nil, fmt.Errorf("db.New: ping: %w", err)
	}
	d := &DB{pool: pool}
	if err := d.EnsureAccountUsernames(); err != nil {
		return nil, fmt.Errorf("ensure account usernames: %w", err)
	}
	if err := d.EnsureIncomingRoutingTables(); err != nil {
		return nil, fmt.Errorf("ensure incoming routing: %w", err)
	}
	if err := d.EnsureReceptionistSettingsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure receptionist settings: %w", err)
	}
	if err := d.EnsureOrganizationsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure organizations table: %w", err)
	}
	if err := d.EnsurePronunciationGuideTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure pronunciation guide table: %w", err)
	}
	if err := d.EnsureUserLoginColumns(); err != nil {
		return nil, fmt.Errorf("db.New: ensure user login columns: %w", err)
	}
	if err := d.EnsureAdminSubscriptionsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure admin subscriptions table: %w", err)
	}
	if _, err := d.pool.Exec(billingOwnershipSchema); err != nil {
		return nil, fmt.Errorf("db.New: ensure subscription ownership table: %w", err)
	}
	if err := d.EnsureUserFeatureFlagsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure user feature flags table: %w", err)
	}
	if err := d.EnsureOrgExotelAccountsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure org exotel accounts table: %w", err)
	}
	if err := d.EnsureTataManagement(); err != nil {
		return nil, fmt.Errorf("db.New: ensure Tata management: %w", err)
	}
	if err := d.EnsureUserAllowedExotelAccountsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure user allowed exotel accounts table: %w", err)
	}
	if err := d.EnsureProductsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure products table: %w", err)
	}
	if err := d.EnsureProductResearchTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure product research jobs: %w", err)
	}
	if err := d.EnsureCampaignsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure campaigns table: %w", err)
	}
	if err := d.EnsureExecutivesTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure executives table: %w", err)
	}
	if err := d.EnsureScheduledCallsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure scheduled calls table: %w", err)
	}
	if err := d.EnsureRBACTables(); err != nil {
		return nil, fmt.Errorf("db.New: ensure RBAC tables: %w", err)
	}
	if err := d.EnsureAgentPresenceTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure agent presence table: %w", err)
	}
	if err := d.EnsureAgentActivitiesTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure agent activities table: %w", err)
	}
	if err := d.EnsureCallTranscriptColumns(); err != nil {
		return nil, fmt.Errorf("db.New: ensure call transcript columns: %w", err)
	}
	if err := d.EnsureCallReviewColumns(); err != nil {
		return nil, fmt.Errorf("db.New: ensure call review columns: %w", err)
	}
	if err := d.EnsureDispositionTables(); err != nil {
		return nil, fmt.Errorf("db.New: ensure disposition tables: %w", err)
	}
	if err := d.EnsureRetrySafetyColumns(); err != nil {
		return nil, err
	}
	if err := d.EnsureAPIKeysTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure API keys table: %w", err)
	}
	if _, err := d.pool.Exec(superAdminAuditSchema); err != nil {
		return nil, fmt.Errorf("db.New: ensure superadmin audit table: %w", err)
	}
	if _, err := d.pool.Exec(passwordResetSchema); err != nil {
		return nil, fmt.Errorf("db.New: ensure password reset table: %w", err)
	}
	if _, err := d.pool.Exec(organizationSuspensionSchema); err != nil {
		return nil, fmt.Errorf("db.New: ensure organization suspension table: %w", err)
	}
	if _, err := d.pool.Exec(organizationRetirementSchema); err != nil {
		return nil, fmt.Errorf("db.New: ensure organization retirement table: %w", err)
	}
	if _, err := d.pool.Exec(teamInviteSchema); err != nil {
		return nil, fmt.Errorf("db.New: ensure team invitations table: %w", err)
	}
	if _, err := d.pool.Exec(sessionVersionSchema); err != nil {
		return nil, fmt.Errorf("db.New: ensure session version table: %w", err)
	}
	if _, err := d.pool.Exec(`DELETE a FROM account_usernames a WHERE ` + staleUsernamePredicate); err != nil {
		return nil, fmt.Errorf("db.New: release stale usernames: %w", err)
	}
	if err := d.EnsureWebSimSessionsTable(); err != nil {
		return nil, fmt.Errorf("db.New: ensure web-sim sessions table: %w", err)
	}
	return d, nil
}

// Close closes the underlying connection pool.
func (d *DB) Close() error { return d.pool.Close() }

// Ping verifies the database connection is still alive.
func (d *DB) Ping() error { return d.pool.Ping() }

// nullString converts an empty string to sql.NullString.
func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

// nullInt64 converts 0 to sql.NullInt64.
func nullInt64(i int64) sql.NullInt64 {
	return sql.NullInt64{Int64: i, Valid: i != 0}
}
