package api

import "testing"

func TestSuperAdminOrganizationPage(t *testing.T) {
	for _, tc := range []struct {
		cursor, size string
		before       int64
		limit        int
		ok           bool
	}{
		{"", "", 0, 25, true},
		{"105", "100", 105, 100, true},
		{"0", "25", 0, 0, false},
		{"abc", "25", 0, 0, false},
		{"", "101", 0, 0, false},
		{"", "-1", 0, 0, false},
	} {
		before, limit, ok := superAdminOrganizationPage(tc.cursor, tc.size)
		if before != tc.before || limit != tc.limit || ok != tc.ok {
			t.Errorf("cursor=%q size=%q: got (%d,%d,%t)", tc.cursor, tc.size, before, limit, ok)
		}
	}
}
