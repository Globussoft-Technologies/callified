package wshandler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/globussoft/callified-backend/internal/dial"
	"github.com/stretchr/testify/require"
)

func TestSuspendedOrganizationCannotJoinBrowserCall(t *testing.T) {
	h := newTestHandler(t)
	h.cfg.JWTSecret = "test-secret"
	h.organizationSuspended = func(_ context.Context, orgID int64) (bool, error) {
		require.EqualValues(t, 7, orgID)
		return true, nil
	}
	ticket, err := dial.AgentTicket(h.cfg.JWTSecret, "call-1", 7, 9)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeAgent(w, httptest.NewRequest(http.MethodGet, "/ws/agent?call_sid=call-1&ticket="+url.QueryEscape(ticket), nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "organization suspended")
}
