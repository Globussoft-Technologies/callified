package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestRevokeTenantAdminAccessGuardsSharedOrganization(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		replacement, livePlan bool
		want                  error
	}{
		{"last admin", false, false, ErrLastActiveTenantAdmin},
		{"billing owner", true, true, ErrAdminBillingNeedsReview},
		{"safe revocation", true, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			d := &DB{pool: pool}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id FROM organizations").WithArgs(int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
			mock.ExpectQuery("SELECT email, LOWER").WithArgs("root@example.com", int64(9), int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"email", "protected"}).AddRow("admin@example.com", false))
			mock.ExpectQuery("SELECT EXISTS .*FROM users").WithArgs(int64(7), int64(9)).
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(tc.replacement))
			if tc.replacement {
				mock.ExpectQuery("SELECT EXISTS .*FROM admin_subscriptions").WithArgs(int64(9), int64(7), "admin@example.com").
					WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(tc.livePlan))
			}
			if tc.want == nil {
				mock.ExpectExec("UPDATE users SET is_active=0").WithArgs(int64(9), int64(7)).
					WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("INSERT INTO user_session_versions").WithArgs(int64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("UPDATE password_reset_tokens SET used=1 WHERE user_id=").WithArgs(int64(9)).
					WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(int64(1), int64(7), "admin.access_revoked:9").
					WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			err = d.RevokeTenantAdminAccess(context.Background(), 7, 9, 1, "root@example.com")
			if tc.want == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.want)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSaveAuditedAdminSubscriptionRollsBackWithoutAudit(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	expiry := time.Now().UTC()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT org_id,id FROM users").WithArgs("admin@example.com").
		WillReturnRows(sqlmock.NewRows([]string{"org_id", "id"}).AddRow(7, 9))
	mock.ExpectQuery("SELECT s.id,COALESCE.*FROM admin_subscriptions").WithArgs("admin@example.com", int64(9), int64(9)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("INSERT INTO admin_subscriptions").WithArgs("admin@example.com", expiry, "trial", false).
		WillReturnResult(sqlmock.NewResult(12, 1))
	mock.ExpectQuery("SELECT subscription_id FROM admin_subscription_owners").WithArgs(int64(12)).WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("INSERT INTO admin_subscription_owners").WithArgs(int64(12), int64(7), int64(9), "admin@example.com").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO user_feature_flags").WithArgs("admin@example.com", false).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(int64(1), int64(7), "billing.subscription_saved:12").
		WillReturnError(errors.New("audit unavailable"))
	mock.ExpectRollback()
	_, err = d.SaveAuditedAdminSubscription(context.Background(), 1, 7, "admin@example.com", expiry, "trial", false, nil)
	require.ErrorContains(t, err, "audit unavailable")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTransferTenantAdminSubscriptionPreservesPlanAndAudits(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id FROM organizations").WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	for _, user := range []struct {
		id    int64
		email string
	}{{9, "old@example.com"}, {10, "new@example.com"}} {
		mock.ExpectQuery("SELECT email FROM users").WithArgs(user.id, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow(user.email))
	}
	mock.ExpectQuery("SELECT s.id,COALESCE.*FROM admin_subscriptions").WithArgs(int64(9), int64(7), "old@example.com").
		WillReturnRows(sqlmock.NewRows([]string{"id", "plan", "email"}).AddRow(12, "manual", "old@example.com"))
	mock.ExpectQuery("SELECT EXISTS .*FROM admin_subscriptions").WithArgs("new@example.com", int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec("UPDATE admin_subscriptions SET admin_email=").WithArgs("new@example.com", int64(12)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT subscription_id FROM admin_subscription_owners").WithArgs(int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"subscription_id"}).AddRow(12))
	mock.ExpectExec("UPDATE admin_subscription_owners").WithArgs(int64(7), int64(10), int64(12)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO user_feature_flags").WithArgs("new@example.com").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(int64(1), int64(7), "billing.transfer:c:9:a").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	require.NoError(t, d.TransferTenantAdminSubscription(context.Background(), 7, 9, 10, 1))
	require.NoError(t, mock.ExpectationsWereMet())
}
