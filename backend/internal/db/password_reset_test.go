package db

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestIssueAdminResetToken(t *testing.T) {
	for _, tc := range []struct {
		name   string
		orgID  int64
		role   string
		active bool
		recent bool
		actor  int64
		root   string
		want   error
	}{
		{"issue and audit", 7, "Admin", true, false, 1, "", nil},
		{"other tenant", 8, "Admin", true, false, 1, "", ErrResetUnavailable},
		{"inactive", 7, "Admin", false, false, 1, "", ErrResetUnavailable},
		{"not an admin", 7, "Agent", true, false, 1, "", ErrResetUnavailable},
		{"cooldown", 7, "Admin", true, true, 1, "", ErrResetCooldown},
		{"self", 7, "Admin", true, false, 9, "", ErrAdminAccessProtected},
		{"protected identity", 7, "Admin", true, false, 1, "ADMIN@example.com", ErrAdminAccessProtected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			d := &DB{pool: pool}
			const token = "token-from-crypto-rand"
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT email,.*FROM users").WithArgs(int64(9)).
				WillReturnRows(sqlmock.NewRows([]string{"email", "role", "org_id", "is_active"}).
					AddRow("admin@example.com", tc.role, tc.orgID, tc.active))
			if tc.want == nil || errors.Is(tc.want, ErrResetCooldown) {
				mock.ExpectQuery("SELECT EXISTS .*FROM password_reset_tokens").WithArgs(int64(9)).
					WillReturnRows(sqlmock.NewRows([]string{"recent"}).AddRow(tc.recent))
			}
			if tc.want == nil {
				mock.ExpectExec("INSERT INTO password_reset_tokens").WithArgs(int64(9), resetTokenDigest(token)).
					WillReturnResult(sqlmock.NewResult(12, 1))
				mock.ExpectExec("INSERT INTO superadmin_audit_events").
					WithArgs(int64(1), int64(7), "admin.password_reset_requested:9").
					WillReturnResult(sqlmock.NewResult(13, 1))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			id, email, err := d.IssueResetToken(context.Background(), 9, token, &AdminResetRequest{
				OrgID: 7, ActorID: tc.actor, ProtectedEmail: tc.root,
			})
			require.ErrorIs(t, err, tc.want)
			if tc.want == nil {
				require.Equal(t, int64(12), id)
				require.Equal(t, "admin@example.com", email)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestRedeemResetTokenTransaction(t *testing.T) {
	updateErr := errors.New("password write failed")
	for _, tc := range []struct {
		name   string
		active bool
		claims int64
		want   error
	}{
		{"success", true, 1, nil},
		{"password write rollback", true, 1, updateErr},
		{"replayed while waiting for lock", true, 0, ErrInvalidReset},
		{"revoked account", false, 0, ErrInvalidReset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			d := &DB{pool: pool}
			const token = "emailed-token"
			digest := resetTokenDigest(token)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id,user_id FROM password_reset_tokens").WithArgs(digest, token, digest, token).
				WillReturnRows(sqlmock.NewRows([]string{"id", "user_id"}).AddRow(12, 9))
			mock.ExpectQuery("SELECT COALESCE.*FROM users").WithArgs(int64(9)).
				WillReturnRows(sqlmock.NewRows([]string{"is_active"}).AddRow(tc.active))
			if tc.active {
				mock.ExpectExec("UPDATE password_reset_tokens SET used=1 WHERE id=").WithArgs(int64(12), int64(9)).
					WillReturnResult(sqlmock.NewResult(0, tc.claims))
			}
			if tc.claims == 1 {
				write := mock.ExpectExec("UPDATE users SET password_hash=").WithArgs(sqlmock.AnyArg(), int64(9))
				if tc.want == nil {
					write.WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectExec("INSERT INTO user_session_versions").WithArgs(int64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectExec("UPDATE password_reset_tokens SET used=1 WHERE user_id=").WithArgs(int64(9)).
						WillReturnResult(sqlmock.NewResult(0, 2))
				} else {
					write.WillReturnError(tc.want)
				}
			}
			if tc.want == nil {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			require.ErrorIs(t, d.RedeemResetToken(context.Background(), token, "new-password1"), tc.want)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
