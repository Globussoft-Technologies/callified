package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestBillingCreditFailureRollsBackSubscription(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	expiry := time.Now()
	actor, orgID, userID, id := int64(1), int64(7), int64(9), int64(22)
	minutes := 10
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT org_id,id FROM users").WithArgs("admin@example.com").
		WillReturnRows(sqlmock.NewRows([]string{"org_id", "id"}).AddRow(orgID, userID))
	mock.ExpectQuery("SELECT s.id,COALESCE.*FROM admin_subscriptions").WithArgs("admin@example.com", userID, userID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "owner_org_id", "owner_user_id", "plan"}).AddRow(id, orgID, userID, "standard"))
	mock.ExpectExec("UPDATE admin_subscriptions SET expires_at=").WithArgs(expiry, "standard", true, id).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT subscription_id FROM admin_subscription_owners").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"subscription_id"}).AddRow(id))
	mock.ExpectExec("UPDATE admin_subscription_owners").WithArgs(orgID, userID, id).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO org_credits .*ON DUPLICATE KEY UPDATE").WithArgs(orgID, DefaultRatePerMinPaise).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT balance_paise, COALESCE").WithArgs(DefaultRatePerMinPaise, orgID).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "rate"}).AddRow(-100, 500))
	mock.ExpectExec("UPDATE org_credits SET balance_paise =").WithArgs(int64(5000), orgID).WillReturnResult(sqlmock.NewResult(0, 1))
	failure := errors.New("ledger unavailable")
	mock.ExpectExec("INSERT INTO credit_transactions").WithArgs(orgID, int64(5100), int64(5000), "superadmin-subscription:22", 500, "Superadmin minutes update").WillReturnError(failure)
	mock.ExpectRollback()
	_, err = d.SaveAuditedAdminSubscription(context.Background(), actor, orgID, "admin@example.com", expiry, "standard", true, &minutes)
	require.ErrorIs(t, err, failure)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRestoreAdminRequiresLatestAccessActionToBeRevocation(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT name FROM organizations").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("Tenant"))
	mock.ExpectQuery("SELECT COALESCE.*FROM users").WithArgs("root@example.com", int64(9), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"active", "protected"}).AddRow(false, false))
	mock.ExpectQuery("SELECT EXISTS.*FROM organization_suspensions").WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"suspended"}).AddRow(false))
	mock.ExpectQuery("SELECT action FROM superadmin_audit_events").WithArgs(int64(7), "admin.access_revoked:9", "admin.access_restored:9").
		WillReturnRows(sqlmock.NewRows([]string{"action"}).AddRow("admin.access_restored:9"))
	mock.ExpectRollback()
	require.ErrorIs(t, d.ManageTenantAdminSession(context.Background(), 7, 9, 1, "root@example.com", true), ErrOrgState)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOrganizationRetirement(t *testing.T) {
	auditErr := errors.New("audit unavailable")
	for _, tc := range []struct {
		name, confirmation string
		request            bool
		err                error
	}{
		{"request", "Northstar", true, nil},
		{"audit rollback", "Northstar", true, auditErr},
		{"wrong name", "Other", true, ErrOrgNameMismatch},
		{"cancel leaves suspension", "Northstar", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			d := &DB{pool: pool}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT name FROM organizations").WithArgs(int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("Northstar"))
			if tc.err != ErrOrgNameMismatch {
				action := "organization.retirement_cancelled"
				if tc.request {
					action = "organization.retirement_requested"
					mock.ExpectQuery("SELECT EXISTS.*FROM organization_retirements").WithArgs(int64(7)).
						WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(false))
					mock.ExpectExec("INSERT INTO organization_retirements").WithArgs(int64(7), int64(1), "Customer requested").
						WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectExec("INSERT INTO organization_suspensions").WithArgs(int64(7), int64(1)).
						WillReturnResult(sqlmock.NewResult(0, 1))
				} else {
					mock.ExpectExec("DELETE FROM organization_retirements").WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				audit := mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(int64(1), int64(7), action)
				if tc.err != nil {
					audit.WillReturnError(tc.err)
				} else {
					audit.WillReturnResult(sqlmock.NewResult(4, 1))
				}
			}
			if tc.err != nil {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}
			require.ErrorIs(t, d.SetOrganizationRetirement(context.Background(), 7, 1, tc.confirmation, "Customer requested", tc.request), tc.err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPendingRetirementBlocksReactivation(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id FROM organizations").WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	mock.ExpectQuery("SELECT EXISTS.*FROM organization_retirements").WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(true))
	mock.ExpectRollback()
	_, err = d.SetOrganizationSuspended(context.Background(), 7, 1, false)
	require.ErrorIs(t, err, ErrRetirementPending)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAuditedBillingCannotReclaimAnotherOwnersContact(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT org_id,id FROM users").WithArgs("admin@example.com").
		WillReturnRows(sqlmock.NewRows([]string{"org_id", "id"}).AddRow(7, 9))
	mock.ExpectQuery("SELECT s.id,COALESCE.*FROM admin_subscriptions").WithArgs("admin@example.com", int64(9), int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "owner_org_id", "owner_user_id", "plan"}).AddRow(22, 6, 8, "standard"))
	mock.ExpectRollback()
	_, err = d.SaveAuditedAdminSubscription(context.Background(), 1, 7, "admin@example.com", time.Now(), "standard", true, nil)
	require.ErrorIs(t, err, ErrBillingOwnershipConflict)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInviteAcceptanceRollsBackWhenUserCreationFails(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT name FROM organizations").WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("Northstar"))
	mock.ExpectQuery("SELECT EXISTS.*FROM organization_suspensions").WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"suspended"}).AddRow(false))
	mock.ExpectExec("UPDATE team_invites").WithArgs(int64(4), int64(7), "token").
		WillReturnResult(sqlmock.NewResult(0, 1))
	failure := errors.New("user already exists")
	mock.ExpectExec("INSERT INTO users").WithArgs("admin@example.com", "hash", "Admin Name", "Admin", int64(7)).WillReturnError(failure)
	mock.ExpectRollback()
	invite := &TeamInvite{ID: 4, OrgID: 7, Token: "token", Email: "admin@example.com", Role: "Admin"}
	require.ErrorIs(t, d.AcceptTeamInvite(context.Background(), invite, "hash", "Admin Name"), failure)
	require.NoError(t, mock.ExpectationsWereMet())
}
