package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/globussoft/callified-backend/internal/config"
	"github.com/globussoft/callified-backend/internal/db"
	"github.com/stretchr/testify/require"
)

func TestTataPermissionCannotBeGrantedThroughTenantPermissions(t *testing.T) {
	for _, role := range []string{db.RoleAdmin, db.RoleTeamLeader, db.RoleAgent, db.RoleExecutive} {
		require.NotContains(t, rolePermissionKeys(role), tataConfigurePermission)
		require.NotContains(t, filterPermissionsForRole(role, []string{tataConfigurePermission}), tataConfigurePermission)
	}
	require.Contains(t, allPermissionKeys(), tataConfigurePermission)
}

func TestTataPoolOperationsRejectTenantAdminBeforeDatabase(t *testing.T) {
	s := &Server{cfg: &config.Config{SuperAdminEmail: "super@example.test"}}
	for _, handler := range []http.HandlerFunc{s.tataOrganizationSetupLock, s.tataOrganizationAccounts} {
		r := httptest.NewRequest("PUT", "/api/admin/tata-accounts/7/assignment", nil)
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "admin@example.test", OrgID: 9, Role: db.RoleAdmin, UserID: 2}))
		w := httptest.NewRecorder()
		handler(w, r)
		require.Equal(t, http.StatusForbidden, w.Code)
	}
}

func TestTataAccountViewsRedactCredentialsWithoutConfigurationAccess(t *testing.T) {
	accounts := []db.OrgExotelAccount{
		{ID: 1, Provider: "tata", IsCentral: true, APIKey: "central-key", APIToken: "central-token", APISecret: "central-secret"},
		{ID: 2, Provider: "tata", APIKey: "own-key", APIToken: "own-token"},
		{ID: 3, Provider: "exotel", APIKey: "other-key", APIToken: "other-token"},
		{ID: 4, Provider: "tata", Direction: "inbound", APIKey: "inbound-key", APIToken: "inbound-token"},
	}
	tenant := providerAccountViews(accounts, true, true, false)
	require.False(t, tenant[0].CanConfigure)
	require.Empty(t, tenant[0].APIKey)
	require.Empty(t, tenant[0].APIToken)
	require.Empty(t, tenant[0].APISecret)
	require.True(t, tenant[1].CanConfigure)
	require.Equal(t, "own-key", tenant[1].APIKey)
	denied := providerAccountViews(accounts, true, false, false)
	require.False(t, denied[1].CanConfigure)
	require.Empty(t, denied[1].APIKey)
	require.Empty(t, denied[1].APIToken)
	require.True(t, denied[3].CanConfigure)
	require.Equal(t, "inbound-key", denied[3].APIKey, "inbound Tata retains the existing global permission")
	require.Equal(t, "other-key", denied[2].APIKey, "other providers retain their existing access")
	encoded, err := json.Marshal(denied)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "central-key")
	require.NotContains(t, string(encoded), "own-token")
	tataOnly := providerAccountViews(accounts, false, true, false)
	require.Len(t, tataOnly, 2)
	super := providerAccountViews(accounts, true, true, true)
	require.True(t, super[0].CanConfigure)
	require.Equal(t, "central-key", super[0].APIKey)
	require.Equal(t, "central-key", accounts[0].APIKey, "response redaction must not mutate dial credentials")
}

func TestTataCentralPoolRejectsInboundBeforeDatabase(t *testing.T) {
	s := &Server{cfg: &config.Config{SuperAdminEmail: "super@example.test"}}
	r := httptest.NewRequest("POST", "/api/admin/tata-accounts", nil)
	r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "super@example.test"}))
	w := httptest.NewRecorder()
	require.False(t, s.requireProviderConfiguration(w, r, "tata", "inbound"))
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestTataOutgoingScopeRecognizesProviderAliasesAndCase(t *testing.T) {
	for _, provider := range []string{"tata", "smartflo", "tata_tele", " TATA ", "SMARTFLO"} {
		require.True(t, isTataOutgoing(provider, "outbound"))
		require.True(t, isTataOutgoing(provider, ""))
		require.False(t, isTataOutgoing(provider, "INBOUND"))
	}
	require.False(t, isTataOutgoing("exotel", "outbound"))
}

func TestTataBulkAssignmentRequiresExplicitArraysAndRejectsClientTenantFields(t *testing.T) {
	s := &Server{cfg: &config.Config{SuperAdminEmail: "super@example.test"}}
	for _, body := range []string{`{}`, `{"account_ids":[]}`, `{"account_ids":null,"expected_account_ids":[]}`, `{"account_ids":[],"expected_account_ids":[],"org_id":12}`} {
		r := httptest.NewRequest("PUT", "/api/admin/organizations/9/tata-accounts", strings.NewReader(body))
		r.SetPathValue("id", "9")
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "super@example.test", UserID: 1}))
		w := httptest.NewRecorder()
		s.tataOrganizationAccounts(w, r)
		require.Equal(t, 400, w.Code)
	}
}

func TestTataOrganizationLockRequiresBooleanAndRejectsTenantOverride(t *testing.T) {
	s := &Server{cfg: &config.Config{SuperAdminEmail: "super@example.test"}}
	for _, body := range []string{`{}`, `{"locked":null}`, `{"locked":"yes"}`, `{"locked":true,"org_id":12}`} {
		r := httptest.NewRequest("PUT", "/api/admin/organizations/9/tata-setup-lock", strings.NewReader(body))
		r.SetPathValue("id", "9")
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "super@example.test", UserID: 1}))
		w := httptest.NewRecorder()
		s.tataOrganizationSetupLock(w, r)
		require.Equal(t, 400, w.Code)
	}
}
