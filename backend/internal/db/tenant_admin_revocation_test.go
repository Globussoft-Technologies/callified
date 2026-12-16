package db

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestTenantMutationsCannotUndoSuperAdminRevocation(t *testing.T) {
	username := "new-name"
	for name, mutate := range map[string]func(*DB) error{
		"update":          func(d *DB) error { return d.UpdateUser(9, 7, "Admin", "Admin", nil, true) },
		"update username": func(d *DB) error { return d.UpdateUser(9, 7, "Admin", "Admin", nil, true, &username) },
		"toggle":          func(d *DB) error { return d.UpdateUserActive(9, 7, true) },
		"change role":     func(d *DB) error { return d.UpdateUserRoleInOrg(9, 7, "Agent") },
		"delete":          func(d *DB) error { return d.DeleteUser(9, 7) },
	} {
		t.Run(name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT email FROM users WHERE id=.*AND org_id=.*FOR UPDATE").WithArgs(int64(9), int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("admin@example.test"))
			mock.ExpectQuery("SELECT action FROM superadmin_audit_events").
				WithArgs(int64(7), "admin.access_revoked:9", "admin.access_restored:9").
				WillReturnRows(sqlmock.NewRows([]string{"action"}).AddRow("admin.access_revoked:9"))
			mock.ExpectRollback()
			require.ErrorIs(t, mutate(&DB{pool: pool}), ErrAdminAccessProtected)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
