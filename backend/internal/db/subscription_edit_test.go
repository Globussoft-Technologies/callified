package db

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestGetAdminSubscriptionReturnsResolvedOwner(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	const owner = "current@example.test"
	mock.ExpectQuery("SELECT s.id, s.admin_email.*WHERE u.email=").WithArgs(owner, owner).
		WillReturnRows(sqlmock.NewRows([]string{"id", "admin_email", "expires_at", "plan", "is_active", "created_at", "updated_at",
			"org_id", "user_id", "owner_linked", "owner_email", "billing_contact_email"}).
			AddRow(22, "legacy@example.test", time.Now(), "Enterprise", true, nil, nil, 7, 9, true, owner, "billing@example.test"))
	subscription, err := d.GetAdminSubscriptionByEmail(owner)
	require.NoError(t, err)
	require.True(t, subscription.OwnerLinked)
	require.Equal(t, owner, subscription.OwnerEmail)
	require.Equal(t, "legacy@example.test", subscription.AdminEmail)
	require.Equal(t, "billing@example.test", subscription.BillingContactEmail)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveSubscriptionWithoutPlanPreservesPlanAndFeatureFlag(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	const owner = "current@example.test"
	actor, orgID, userID, id := int64(1), int64(7), int64(9), int64(22)
	expiry := time.Now()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT org_id,id FROM users").WithArgs(owner).
		WillReturnRows(sqlmock.NewRows([]string{"org_id", "id"}).AddRow(orgID, userID))
	mock.ExpectQuery("SELECT s.id,COALESCE.*FROM admin_subscriptions").WithArgs(owner, userID, userID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "owner_org_id", "owner_user_id", "plan"}).AddRow(id, orgID, userID, "Enterprise"))
	mock.ExpectExec("UPDATE admin_subscriptions SET expires_at=\\?,is_active=").WithArgs(expiry, true, id).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT subscription_id FROM admin_subscription_owners").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"subscription_id"}).AddRow(id))
	mock.ExpectExec("UPDATE admin_subscription_owners").WithArgs(orgID, userID, id).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(actor, orgID, "billing.subscription_saved:22").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	savedPlan, err := d.SaveAuditedAdminSubscription(context.Background(), actor, orgID, owner, expiry, "", true, nil)
	require.NoError(t, err)
	require.Equal(t, "Enterprise", savedPlan)
	require.NoError(t, mock.ExpectationsWereMet())
}
