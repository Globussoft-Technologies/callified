package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestUsernameValidation(t *testing.T) {
	for _, value := range []string{"sumit123", "sri.lekha", "sales-team", "abc_9", "user_123"} {
		require.True(t, ValidUsername(value), value)
	}
	for _, value := range []string{"", "ab", "1sumit", "sumit@example.com", "a b", "a';DROP TABLE users;--"} {
		require.False(t, ValidUsername(value), value)
	}
	require.Equal(t, "sumit123", NormalizeUsername(" Sumit123 "))
}
func TestUsernameAndEmailResolveSameAccount(t *testing.T) {
	for _, identifier := range []string{"Sumit123", "SUMIT@example.com"} {
		t.Run(identifier, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			d := &DB{pool: pool}
			if identifier == "Sumit123" {
				mock.ExpectQuery("SELECT email FROM account_usernames WHERE username=\\?").WithArgs("sumit123").WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("sumit@example.com"))
			}
			mock.ExpectQuery("SELECT id, COALESCE.*FROM users WHERE email = \\?").WithArgs("sumit@example.com").WillReturnRows(sqlmock.NewRows([]string{"id", "org", "email", "hash", "name", "role", "manager", "active", "login", "version"}).AddRow(42, 7, "sumit@example.com", "hash", "Sumit", "Admin", nil, true, "", 3))
			user, err := d.GetUserByLogin(identifier)
			require.NoError(t, err)
			require.EqualValues(t, 42, user.ID)
			require.EqualValues(t, 7, user.OrgID)
			require.Equal(t, "sumit@example.com", user.Email)
			require.EqualValues(t, 3, user.SessionVersion)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
func TestUnknownUsernameDoesNotResolveAccount(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectQuery("SELECT email FROM account_usernames").WithArgs("unknown").WillReturnError(sql.ErrNoRows)
	user, err := d.GetUserByLogin("unknown")
	require.NoError(t, err)
	require.Nil(t, user)
	require.NoError(t, mock.ExpectationsWereMet())
}
func TestUsernameCannotBeClaimedByAnotherEmail(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	mock.ExpectBegin()
	tx, err := pool.Begin()
	require.NoError(t, err)
	mock.ExpectExec("DELETE a FROM account_usernames").WithArgs("other@example.com", "sumit123").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO account_usernames").WithArgs("other@example.com", "sumit123").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT email FROM account_usernames").WithArgs("sumit123").WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("sumit@example.com"))
	require.ErrorIs(t, reserveAccountUsername(context.Background(), tx, "other@example.com", "sumit123"), ErrUsernameUnavailable)
	mock.ExpectRollback()
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestEmailOnlyAccountHasNoUsername(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectQuery("SELECT username FROM account_usernames WHERE email=\\?").WithArgs("emailonly@example.com").WillReturnError(sql.ErrNoRows)
	name, err := d.GetAccountUsername(&User{ID: 7, Email: "emailonly@example.com"})
	require.NoError(t, err)
	require.Empty(t, name)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestManagedUserWithUsernameCommitsTogether(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectExec("DELETE a FROM account_usernames").WithArgs("agent@example.com", "agent.one").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO account_usernames").WithArgs("agent@example.com", "agent.one").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery("SELECT email FROM account_usernames").WithArgs("agent.one").WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("agent@example.com"))
	manager := int64(9)
	mock.ExpectExec("INSERT INTO users").WithArgs("agent@example.com", "hash", "Agent One", "Agent", int64(7), int64(9)).WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectCommit()
	id, err := d.CreateManagedUser("agent@example.com", "hash", "Agent One", "Agent", 7, &manager, " Agent.One ")
	require.NoError(t, err)
	require.EqualValues(t, 42, id)
	require.NoError(t, mock.ExpectationsWereMet())
}
func TestManagedUserDuplicateUsernameRollsBack(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectExec("DELETE a FROM account_usernames").WithArgs("agent@example.com", "taken").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO account_usernames").WithArgs("agent@example.com", "taken").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT email FROM account_usernames").WithArgs("taken").WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("other-org@example.com"))
	mock.ExpectRollback()
	_, err = d.CreateManagedUser("agent@example.com", "hash", "Agent", "Agent", 7, nil, "taken")
	require.ErrorIs(t, err, ErrUsernameUnavailable)
	require.NoError(t, mock.ExpectationsWereMet())
}
func TestManagedUserUsernameMayBeBlank(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectExec("DELETE a FROM account_usernames").WithArgs("agent@example.com", "").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO users").WithArgs("agent@example.com", "hash", "Agent", "Agent", int64(7), nil).WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectCommit()
	id, err := d.CreateManagedUser("agent@example.com", "hash", "Agent", "Agent", 7, nil, "")
	require.NoError(t, err)
	require.EqualValues(t, 42, id)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsernameEditRejectsOtherOrganization(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email FROM users WHERE id=.*AND org_id=.*FOR UPDATE").WithArgs(int64(42), int64(8)).WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	name := "newname"
	err = d.UpdateUser(42, 8, "Agent", "Agent", nil, true, &name)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.NoError(t, mock.ExpectationsWereMet())
}
func TestUsernameCanBeClearedWithoutChangingEmail(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email FROM users WHERE id=.*AND org_id=.*FOR UPDATE").WithArgs(int64(42), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("agent@example.com"))
	mock.ExpectQuery("SELECT action FROM superadmin_audit_events").WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("DELETE FROM account_usernames WHERE email=").WithArgs("agent@example.com").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE users SET full_name=").WithArgs("Agent", "Agent", nil, true, int64(42), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	name := ""
	require.NoError(t, d.UpdateUser(42, 7, "Agent", "Agent", nil, true, &name))
	require.NoError(t, mock.ExpectationsWereMet())
}
func TestDuplicateUsernameEditRollsBackUserChanges(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email FROM users WHERE id=").WithArgs(int64(42), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("agent@example.com"))
	mock.ExpectQuery("SELECT action FROM superadmin_audit_events").WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("DELETE a FROM account_usernames").WithArgs("agent@example.com", "taken").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO account_usernames").WithArgs("agent@example.com", "taken").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT email FROM account_usernames").WithArgs("taken").WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("other@example.com"))
	mock.ExpectRollback()
	name := "taken"
	require.ErrorIs(t, d.UpdateUser(42, 7, "Changed Name", "Agent", nil, true, &name), ErrUsernameUnavailable)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeleteUserAndUsernameRollBackTogether(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email FROM users WHERE id=.*AND org_id=.*FOR UPDATE").WithArgs(int64(42), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("agent@example.com"))
	mock.ExpectQuery("SELECT action FROM superadmin_audit_events").WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("DELETE FROM account_usernames WHERE email=").WithArgs("agent@example.com").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DELETE FROM users WHERE id=.*AND org_id=").WithArgs(int64(42), int64(7)).WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()
	require.ErrorIs(t, d.DeleteUser(42, 7), sql.ErrConnDone)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeleteUserWrongTenantCannotReleaseUsername(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email FROM users WHERE id=.*AND org_id=.*FOR UPDATE").WithArgs(int64(42), int64(8)).WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	require.NoError(t, d.DeleteUser(42, 8))
	require.NoError(t, mock.ExpectationsWereMet())
}
