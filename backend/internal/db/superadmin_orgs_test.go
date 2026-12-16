package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestPreviewOrganizationDeletion(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectQuery("FROM organizations o WHERE o.id=\\?").WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"name", "members", "subscriptions", "leads", "campaigns", "transcripts"}).
			AddRow("Shared organization", 5, 2, 12, 3, 9))
	p, err := d.PreviewOrganizationDeletion(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, &OrganizationDeletionPreview{ID: 7, Name: "Shared organization", Members: 5, Subscriptions: 2, Leads: 12, Campaigns: 3, Transcripts: 9}, p)
	mock.ExpectQuery("FROM organizations o WHERE o.id=\\?").WithArgs(int64(8)).WillReturnError(sql.ErrNoRows)
	p, err = d.PreviewOrganizationDeletion(context.Background(), 8)
	require.NoError(t, err)
	require.Nil(t, p)
	mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(int64(1), int64(7)).WillReturnResult(sqlmock.NewResult(1, 1))
	require.NoError(t, d.RecordOrganizationDeletionPreview(context.Background(), 1, 7))
	require.NoError(t, mock.ExpectationsWereMet())
}
