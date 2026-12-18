package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

// Run only against a fresh disposable database named callified_tata_test.
func TestTataManagementMySQL(t *testing.T) {
	dsn := os.Getenv("TATA_MANAGEMENT_TEST_DSN")
	if dsn == "" {
		t.Skip("set TATA_MANAGEMENT_TEST_DSN for a disposable MySQL fixture")
	}
	cfg, err := mysql.ParseDSN(dsn)
	require.NoError(t, err)
	require.Equal(t, "callified_tata_test", cfg.DBName)
	pool, err := sql.Open("mysql", dsn)
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, pool.Ping())
	d := &DB{pool: pool}
	ctx := context.Background()
	for _, ddl := range []string{
		`CREATE TABLE organizations(id BIGINT PRIMARY KEY,name VARCHAR(100))`,
		`CREATE TABLE users(id BIGINT PRIMARY KEY,org_id BIGINT,role VARCHAR(30),is_active BOOL,email VARCHAR(255) NOT NULL DEFAULT '') DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE account_usernames(email VARCHAR(255) PRIMARY KEY,username VARCHAR(32)) DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE organization_suspensions(org_id BIGINT PRIMARY KEY)`,
		`CREATE TABLE organization_retirements(org_id BIGINT PRIMARY KEY)`,
		`CREATE TABLE campaigns(id BIGINT PRIMARY KEY,org_id BIGINT,exotel_account_id BIGINT NULL)`,
		`CREATE TABLE superadmin_audit_events(id BIGINT AUTO_INCREMENT PRIMARY KEY,actor_user_id BIGINT,target_org_id BIGINT,action VARCHAR(255))`,
	} {
		_, err = pool.Exec(ddl)
		require.NoError(t, err)
	}
	require.NoError(t, d.EnsureOrgExotelAccountsTable())
	require.NoError(t, d.EnsureUserAllowedExotelAccountsTable())
	require.NoError(t, d.EnsureTataManagement())
	require.NoError(t, d.EnsureTataManagement())
	_, err = pool.Exec(`INSERT INTO organizations(id,name) VALUES(9,'Synthetic A'),(12,'Synthetic B'),(20,'Synthetic C'),(30,'Synthetic D')`)
	require.NoError(t, err)
	_, err = pool.Exec(`INSERT INTO users(id,org_id,role,is_active) VALUES(1,9,'Admin',TRUE),(2,9,'Agent',TRUE),(3,12,'Admin',TRUE),(4,9,'Admin',TRUE),(5,9,'SuperAdmin',TRUE),(6,9,'Executive',TRUE),(7,12,'Agent',TRUE),(8,12,'Executive',TRUE)`)
	require.NoError(t, err)
	_, err = pool.Exec(`UPDATE users SET email=CONCAT('user',id,'@example.test')`)
	require.NoError(t, err)
	_, err = pool.Exec(`INSERT INTO account_usernames VALUES('user4@example.test','admin.alias')`)
	require.NoError(t, err)
	ids := []int64{}
	for i := 0; i < 5; i++ {
		owner := int64(0)
		if i == 0 {
			owner = 9
		}
		id, err := d.CreateOrgExotelAccount(owner, "tata", fmt.Sprintf("Synthetic DID %d", i), "support-key", "smartflo-token", "", "", fmt.Sprintf("91999900000%d", i), "9999000002", "exoml", "outbound", "", "", true)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	secret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	require.NoError(t, d.SetTataStreamSecret(ids[0], 9, secret))
	require.NoError(t, d.MarkTataStreamVerified(ctx, ids[0], 9, secret))
	_, err = pool.Exec(`UPDATE org_exotel_accounts SET assignment_version=3 WHERE id=?`, ids[0])
	require.NoError(t, err)
	// Legacy exclusive membership migrates without changing credentials or tickets.
	require.NoError(t, d.EnsureTataSharing())
	a, err := d.GetCentralTataAccount(ids[0])
	require.NoError(t, err)
	require.Equal(t, int64(0), a.OrgID)
	require.Equal(t, []int64{9}, a.AssignedOrgIDs)
	tenant, err := d.GetOrgExotelAccountByID(ids[0], 9)
	require.NoError(t, err)
	require.Equal(t, int64(3), tenant.AssignmentVersion)
	require.Equal(t, int64(9), tenant.OrgID)
	missing, err := d.GetOrgExotelAccountByID(ids[0], 12)
	require.NoError(t, err)
	require.Nil(t, missing)
	ownID, err := d.CreateOrgExotelAccount(9, "tata", "Tenant owned", "own-key", "own-token", "", "", "919999000099", "9999000099", "exoml", "outbound", "", "")
	require.NoError(t, err)
	require.NoError(t, d.SetTataOrganizationAccounts(ctx, 1, 9, ids, []int64{ids[0]}))
	require.NoError(t, d.SetTataOrganizationAccounts(ctx, 1, 12, ids, nil))
	choices, err := d.TataOrganizationAccountChoices(ctx, 9)
	require.NoError(t, err)
	require.Len(t, choices, 5)
	for _, c := range choices {
		require.True(t, c.Assigned)
	}
	a, err = d.GetCentralTataAccount(ids[0])
	require.NoError(t, err)
	require.Equal(t, []int64{9, 12}, a.AssignedOrgIDs)
	for _, org := range []int64{9, 12} {
		creds, err := d.GetOrgExotelAccountCreds(ids[0], org)
		require.NoError(t, err)
		require.True(t, creds.IsSet())
		require.Equal(t, "support-key", creds.APIKey)
		ready, err := d.TataStreamReady(ctx, ids[0], org)
		require.NoError(t, err)
		require.True(t, ready)
	}
	// All organization admins can use it; Agent and Executive access stays explicit.
	for _, pair := range [][2]int64{{1, 9}, {4, 9}, {5, 9}, {3, 12}} {
		ok, err := d.CanUseProviderAccount(ctx, ids[0], pair[1], pair[0])
		require.NoError(t, err)
		require.True(t, ok)
	}
	for _, pair := range [][2]int64{{2, 9}, {6, 9}, {7, 12}, {8, 12}, {2, 12}} {
		ok, err := d.CanUseProviderAccount(ctx, ids[0], pair[1], pair[0])
		require.NoError(t, err)
		require.False(t, ok)
	}
	require.NoError(t, d.SetUserAllowedExotelAccountIDs(2, 9, []int64{ids[0], ids[1]}))
	require.NoError(t, d.SetUserAllowedExotelAccountIDs(6, 9, []int64{ids[0]}))
	require.NoError(t, d.SetUserAllowedExotelAccountIDs(7, 12, []int64{ids[0]}))
	require.NoError(t, d.SetUserAllowedExotelAccountIDs(8, 12, []int64{ids[0]}))
	for _, pair := range [][2]int64{{2, 9}, {6, 9}, {7, 12}, {8, 12}} {
		ok, err := d.CanUseProviderAccount(ctx, ids[0], pair[1], pair[0])
		require.NoError(t, err)
		require.True(t, ok)
	}
	orgs, err := d.ListTataAssignmentOrganizations(ctx, "admin.alias", "all", 0, 26)
	require.NoError(t, err)
	require.Len(t, orgs, 1)
	require.Equal(t, int64(9), orgs[0].ID)
	require.Len(t, orgs[0].AdminEmails, 3)
	orgs, err = d.ListTataAssignmentOrganizations(ctx, "user2@example.test", "all", 0, 26)
	require.NoError(t, err)
	require.Empty(t, orgs)
	orgs, err = d.ListTataAssignmentOrganizations(ctx, "", "assigned", 0, 26)
	require.NoError(t, err)
	require.Len(t, orgs, 2)
	_, err = pool.Exec(`INSERT INTO campaigns VALUES(1,9,?),(2,12,?),(3,9,?)`, ids[0], ids[0], ids[1])
	require.NoError(t, err)
	require.NoError(t, d.SetTataOrganizationAccounts(ctx, 1, 9, ids[1:], ids))
	old, err := d.GetOrgExotelAccountByID(ids[0], 9)
	require.NoError(t, err)
	require.Nil(t, old)
	other, err := d.GetOrgExotelAccountByID(ids[0], 12)
	require.NoError(t, err)
	require.NotNil(t, other)
	require.Equal(t, int64(1), other.AssignmentVersion)
	grants, err := d.GetUserAllowedExotelAccountIDs(2)
	require.NoError(t, err)
	require.Equal(t, []int64{ids[1]}, grants)
	grants, err = d.GetUserAllowedExotelAccountIDs(6)
	require.NoError(t, err)
	require.Empty(t, grants)
	for _, user := range []int64{7, 8} {
		grants, err = d.GetUserAllowedExotelAccountIDs(user)
		require.NoError(t, err)
		require.Equal(t, []int64{ids[0]}, grants)
	}
	var linked sql.NullInt64
	require.NoError(t, pool.QueryRow(`SELECT exotel_account_id FROM campaigns WHERE id=1`).Scan(&linked))
	require.False(t, linked.Valid)
	require.NoError(t, pool.QueryRow(`SELECT exotel_account_id FROM campaigns WHERE id=2`).Scan(&linked))
	require.Equal(t, ids[0], linked.Int64)
	owned, err := d.TataAccountBelongsToOrg(ctx, ids[0], 9, 3)
	require.NoError(t, err)
	require.False(t, owned)
	owned, err = d.TataAccountBelongsToOrg(ctx, ids[0], 12, 1)
	require.NoError(t, err)
	require.True(t, owned)
	require.NoError(t, d.SetTataOrganizationAccounts(ctx, 1, 9, ids, ids[1:]))
	owned, err = d.TataAccountBelongsToOrg(ctx, ids[0], 9, 3)
	require.NoError(t, err)
	require.False(t, owned)
	owned, err = d.TataAccountBelongsToOrg(ctx, ids[0], 9, 5)
	require.NoError(t, err)
	require.True(t, owned)
	owned, err = d.TataAccountBelongsToOrg(ctx, ids[0], 12, 1)
	require.NoError(t, err)
	require.True(t, owned)
	require.ErrorIs(t, d.SetTataOrganizationAccounts(ctx, 1, 9, nil, nil), ErrTataAssignmentsChanged)
	require.ErrorIs(t, d.SetTataOrganizationAccounts(ctx, 1, 9, []int64{ownID}, ids), ErrTataInvalidAccounts)
	require.ErrorIs(t, d.SetTataOrganizationAccounts(ctx, 1, 9, []int64{ids[0], ids[0]}, ids), ErrTataInvalidAccounts)
	require.ErrorIs(t, d.SetTataOrganizationAccounts(ctx, 1, 9, []int64{999999}, ids), ErrTataInvalidAccounts)
	require.ErrorIs(t, d.DeleteOrgExotelAccount(ids[0], 0, true), ErrTataAccountAssigned)
	require.NoError(t, d.SetTataOrganizationAccounts(ctx, 1, 9, nil, ids))
	own, err := d.GetOrgExotelAccountByID(ownID, 9)
	require.NoError(t, err)
	require.NotNil(t, own)
	// Independent organizations can concurrently select the same five numbers.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, org := range []int64{9, 20} {
		wg.Add(1)
		go func(org int64) { defer wg.Done(); errs <- d.SetTataOrganizationAccounts(ctx, 1, org, ids, nil) }(org)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	a, err = d.GetCentralTataAccount(ids[0])
	require.NoError(t, err)
	require.Equal(t, []int64{9, 12, 20}, a.AssignedOrgIDs)
	// Concurrent edits of the same organization reject the stale snapshot.
	errs = make(chan error, 2)
	for _, id := range []int64{ids[0], ids[1]} {
		wg.Add(1)
		go func(id int64) { defer wg.Done(); errs <- d.SetTataOrganizationAccounts(ctx, 1, 30, []int64{id}, nil) }(id)
	}
	wg.Wait()
	close(errs)
	success, conflicts := 0, 0
	for err := range errs {
		if err == nil {
			success++
		} else {
			require.ErrorIs(t, err, ErrTataAssignmentsChanged)
			conflicts++
		}
	}
	require.Equal(t, 1, success)
	require.Equal(t, 1, conflicts)
	// Failed audit writes roll back membership, grant cleanup, and campaign cleanup.
	require.NoError(t, d.SetUserAllowedExotelAccountIDs(2, 9, []int64{ids[0]}))
	_, err = pool.Exec(`UPDATE campaigns SET exotel_account_id=? WHERE id=1`, ids[0])
	require.NoError(t, err)
	_, err = pool.Exec(`CREATE TRIGGER reject_tata_audit BEFORE INSERT ON superadmin_audit_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='synthetic audit failure'`)
	require.NoError(t, err)
	require.Error(t, d.SetTataOrganizationAccounts(ctx, 1, 9, nil, ids))
	grants, err = d.GetUserAllowedExotelAccountIDs(2)
	require.NoError(t, err)
	require.Equal(t, []int64{ids[0]}, grants)
	require.NoError(t, pool.QueryRow(`SELECT exotel_account_id FROM campaigns WHERE id=1`).Scan(&linked))
	require.Equal(t, ids[0], linked.Int64)
	_, err = pool.Exec(`DROP TRIGGER reject_tata_audit`)
	require.NoError(t, err)
	require.NoError(t, d.SetTataOrganizationAccounts(ctx, 1, 9, nil, ids))
	require.NoError(t, d.EnsureTataSharing())
	old, err = d.GetOrgExotelAccountByID(ids[0], 9)
	require.NoError(t, err)
	require.Nil(t, old, "startup must not resurrect an unchecked legacy assignment")
	ready, err := d.TataStreamReady(ctx, ids[0], 12)
	require.NoError(t, err)
	require.True(t, ready)
	resolved, err := d.GetTataAccountByStreamSecret(ctx, secret)
	require.NoError(t, err)
	require.True(t, resolved.IsCentral)
	require.Equal(t, int64(0), resolved.OrgID)
	// Concurrent delete versus Apply cannot both succeed or orphan an active grant.
	_, err = pool.Exec(`INSERT INTO organizations(id,name) VALUES(40,'Synthetic Delete Race')`)
	require.NoError(t, err)
	raceID, err := d.CreateOrgExotelAccount(0, "tata", "Delete Race", "key", "token", "", "", "919999000088", "9999000088", "exoml", "outbound", "", "", true)
	require.NoError(t, err)
	raceResults := make(chan struct {
		operation string
		err       error
	}, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		raceResults <- struct {
			operation string
			err       error
		}{"delete", d.DeleteOrgExotelAccount(raceID, 0, true)}
	}()
	go func() {
		defer wg.Done()
		raceResults <- struct {
			operation string
			err       error
		}{"apply", d.SetTataOrganizationAccounts(ctx, 1, 40, []int64{raceID}, nil)}
	}()
	wg.Wait()
	close(raceResults)
	succeeded := 0
	for result := range raceResults {
		if result.err == nil {
			succeeded++
		} else if mysqlErr := new(mysql.MySQLError); errors.As(result.err, &mysqlErr) && mysqlErr.Number == 1213 {
			// InnoDB may abort the loser when range locks intersect. The
			// transaction rolls back; the successful operation must remain safe.
		} else if result.operation == "delete" {
			require.ErrorIs(t, result.err, ErrTataAccountAssigned)
		} else {
			require.ErrorIs(t, result.err, ErrTataInvalidAccounts)
		}
	}
	require.Equal(t, 1, succeeded)
	var orphans int
	require.NoError(t, pool.QueryRow(`SELECT COUNT(*) FROM tata_account_organizations ta LEFT JOIN org_exotel_accounts a ON a.id=ta.account_id WHERE ta.active=1 AND a.id IS NULL`).Scan(&orphans))
	require.Zero(t, orphans)
	// The organization-wide lock controls configuration, not calling or agent access.
	for _, user := range []int64{1, 4} {
		allowed, err := d.CanManageTataAccounts(user, 9)
		require.NoError(t, err)
		require.False(t, allowed, "default is locked")
	}
	require.NoError(t, d.SetTataSetupLocked(ctx, 1, 9, false))
	for _, user := range []int64{1, 4} {
		allowed, err := d.CanManageTataAccounts(user, 9)
		require.NoError(t, err)
		require.True(t, allowed, "all organization admins can configure when unlocked")
	}
	for _, user := range []int64{2, 6} {
		allowed, err := d.CanManageTataAccounts(user, 9)
		require.NoError(t, err)
		require.False(t, allowed, "Agents and Executives never receive configuration access")
	}
	allowed, err := d.CanManageTataAccounts(3, 12)
	require.NoError(t, err)
	require.False(t, allowed, "another organization remains locked")
	// Audit failures must not change the lock.
	_, err = pool.Exec(`CREATE TRIGGER reject_lock_audit BEFORE INSERT ON superadmin_audit_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='synthetic audit failure'`)
	require.NoError(t, err)
	require.Error(t, d.SetTataSetupLocked(ctx, 1, 9, true))
	allowed, err = d.CanManageTataAccounts(1, 9)
	require.NoError(t, err)
	require.True(t, allowed)
	_, err = pool.Exec(`DROP TRIGGER reject_lock_audit`)
	require.NoError(t, err)
	require.NoError(t, d.SetTataSetupLocked(ctx, 1, 9, true))
	allowed, err = d.CanManageTataAccounts(1, 9)
	require.NoError(t, err)
	require.False(t, allowed)
	canCall, err := d.CanUseProviderAccount(ctx, ids[0], 12, 3)
	require.NoError(t, err)
	require.True(t, canCall, "lock does not remove assigned calling access")
}
