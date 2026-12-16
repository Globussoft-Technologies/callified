package db

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestOrganizationSuspensionIsAuditedAtomically(t *testing.T) {
	for _, auditFails := range []bool{false, true} {
		pool, mock, err := sqlmock.New()
		require.NoError(t, err)
		d := &DB{pool: pool}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT id FROM organizations WHERE id=\\? FOR UPDATE").
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
		mock.ExpectExec("INSERT IGNORE INTO organization_suspensions").WithArgs(int64(7), int64(1)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		audit := mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(int64(1), int64(7), "organization.suspended")
		if auditFails {
			audit.WillReturnError(errors.New("audit unavailable"))
			mock.ExpectRollback()
		} else {
			audit.WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
		}
		found, err := d.SetOrganizationSuspended(context.Background(), 7, 1, true)
		if auditFails {
			require.Error(t, err)
			require.False(t, found)
		} else {
			require.NoError(t, err)
			require.True(t, found)
		}
		require.NoError(t, mock.ExpectationsWereMet())
		pool.Close()
	}
}
