package api

import (
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestTataOrganizationsRejectInvalidFiltersBeforeDatabase(t *testing.T) {
	for _, query := range []string{"status=invalid", "limit=101", "before=-1"} {
		s := &Server{}
		w := httptest.NewRecorder()
		s.listTataAssignmentOrganizations(w, httptest.NewRequest("GET", "/api/admin/tata-organizations?"+query, nil))
		require.Equal(t, 400, w.Code)
	}
}
