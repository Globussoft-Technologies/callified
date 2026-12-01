package api

import (
	"testing"

	"github.com/globussoft/callified-backend/internal/db"
	"github.com/stretchr/testify/require"
)

func TestRevokedTokenDoesNotBecomeValidAfterRestore(t *testing.T) {
	user := &db.User{ID: 9, OrgID: 7, IsActive: true}
	legacy := &jwtClaims{OrgID: 7}
	old := &jwtClaims{UserID: 9, OrgID: 7, SessionVersion: 0}
	require.True(t, legacy.matchesUser(user))
	require.True(t, old.matchesUser(user))
	user.IsActive = false
	user.SessionVersion++
	require.False(t, old.matchesUser(user))
	user.IsActive = true
	user.SessionVersion++
	require.False(t, legacy.matchesUser(user))
	require.False(t, old.matchesUser(user))
	fresh := &jwtClaims{UserID: 9, OrgID: 7, SessionVersion: user.SessionVersion}
	require.True(t, fresh.matchesUser(user))
	fresh.UserID = 8
	require.False(t, fresh.matchesUser(user))
}
