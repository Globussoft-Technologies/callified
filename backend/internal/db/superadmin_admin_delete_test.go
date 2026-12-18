package db

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestDeleteTenantAdminProtectsOperatorAndConfiguredIdentity(t *testing.T) {
	require.ErrorIs(t, (&DB{}).DeleteTenantAdmin(context.Background(), 7, 1, 1, "root@example.test"), ErrAdminAccessProtected)
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id FROM organizations").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	mock.ExpectQuery("SELECT email,COALESCE").WithArgs("ROOT@example.test", int64(9), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"email", "active", "protected"}).AddRow("root@example.test", true, true))
	mock.ExpectRollback()
	require.ErrorIs(t, (&DB{pool: pool}).DeleteTenantAdmin(context.Background(), 7, 9, 1, "ROOT@example.test"), ErrAdminAccessProtected)
	require.NoError(t, mock.ExpectationsWereMet())
}
