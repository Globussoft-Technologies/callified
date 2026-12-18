package db

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestTataOrganizationSearchFiltersAndReturnsOneRowWithAdminEmails(t *testing.T) {
	for _, status := range []string{"all", "assigned", "unassigned"} {
		t.Run(status, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer pool.Close()
			d := &DB{pool: pool}
			pattern := "SELECT o.id,o.name,.*JSON_ARRAYAGG.*u.role IN.*FROM organizations o WHERE.*ORDER BY o.id DESC LIMIT"
			if status == "unassigned" {
				pattern = "SELECT o.id,o.name,.*FROM organizations o WHERE.*AND NOT EXISTS.*ta.org_id=o.id.*ORDER BY o.id DESC LIMIT"
			}
			mock.ExpectQuery(pattern).WithArgs(int64(40), int64(40), "admin", "admin", "admin", "admin", "admin", 26).WillReturnRows(sqlmock.NewRows([]string{"id", "name", "locked", "dids", "emails", "assigned", "suspended", "retiring"}).AddRow(9, "Synthetic Org", true, `["919999000002","919999000001","919999000001"]`, `["second@example.test","first@example.test"]`, status == "assigned", false, false))
			orgs, err := d.ListTataAssignmentOrganizations(context.Background(), "admin", status, 40, 26)
			require.NoError(t, err)
			require.Len(t, orgs, 1)
			require.Equal(t, int64(9), orgs[0].ID)
			require.True(t, orgs[0].TataSetupLocked)
			require.Equal(t, []string{"first@example.test", "second@example.test"}, orgs[0].AdminEmails)
			require.Equal(t, status == "assigned", orgs[0].Assigned)
			require.Equal(t, []string{"919999000001", "919999000002"}, orgs[0].AssignedDIDs)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
