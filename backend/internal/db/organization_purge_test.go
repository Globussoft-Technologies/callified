package db

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestPurgeEmptyRetiredOrganization(t *testing.T) {
	for _, tc := range []struct {
		name              string
		requester         int64
		drained, occupied bool
		want              error
	}{
		{"cannot approve own request", 1, true, false, ErrPurgeApproval},
		{"must wait for drain period", 2, false, false, ErrPurgeApproval},
		{"keeps nonempty organization", 2, true, true, ErrPurgeDataRemaining},
		{"purges only empty organization", 2, true, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			d := &DB{pool: pool}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT name FROM organizations").WithArgs(int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("Tenant"))
			mock.ExpectQuery("SELECT requested_by").WithArgs(int64(7), int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"actor", "drained", "suspended"}).AddRow(tc.requester, tc.drained, true))
			if tc.want != ErrPurgeApproval {
				mock.ExpectQuery("FROM information_schema.COLUMNS").
					WillReturnRows(sqlmock.NewRows([]string{"table", "column"}).AddRow("users", "org_id"))
				mock.ExpectQuery("FROM `users` WHERE `org_id`").WithArgs(int64(7)).
					WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(tc.occupied))
			}
			if tc.want == nil {
				mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(int64(1), int64(7), "organization.permanently_deleted").
					WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("DELETE FROM organizations").WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectQuery("FROM organization_suspensions").WithArgs(int64(7), int64(7), int64(7)).
					WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			require.ErrorIs(t, d.PurgeEmptyRetiredOrganization(context.Background(), 7, 1, "Tenant"), tc.want)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
