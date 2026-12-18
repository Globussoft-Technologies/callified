package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestTataOrganizationLockIsAuditedAndScoped(t *testing.T) {
	for _, locked := range []bool{false, true} {
		t.Run(map[bool]string{true: "lock", false: "unlock"}[locked], func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			d := &DB{pool: pool}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT tata_setup_locked FROM organizations WHERE id=\\? FOR UPDATE").WithArgs(int64(9)).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(!locked))
			mock.ExpectExec("UPDATE organizations SET tata_setup_locked=\\? WHERE id=\\?").WithArgs(locked, int64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
			action := "tata.setup_locked:false"
			if locked {
				action = "tata.setup_locked:true"
			}
			mock.ExpectExec("INSERT INTO superadmin_audit_events").WithArgs(int64(1), int64(9), action).WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
			require.NoError(t, d.SetTataSetupLocked(context.Background(), 1, 9, locked))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestTataOrganizationLockRejectsMissingOrganizationWithoutWrites(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT tata_setup_locked FROM organizations WHERE id=\\? FOR UPDATE").WithArgs(int64(9)).WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	require.ErrorIs(t, d.SetTataSetupLocked(context.Background(), 1, 9, false), ErrTataAccountUnavailable)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTataStreamOwnershipChecksAssignmentVersion(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	for _, version := range []int64{1, 3} {
		mock.ExpectQuery("SELECT EXISTS.*ta.assignment_version=\\?").WithArgs(int64(7), int64(9), version, int64(9), version).WillReturnRows(sqlmock.NewRows([]string{"owned"}).AddRow(version == 3))
		owned, err := d.TataAccountBelongsToOrg(context.Background(), 7, 9, version)
		require.NoError(t, err)
		require.Equal(t, version == 3, owned)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
