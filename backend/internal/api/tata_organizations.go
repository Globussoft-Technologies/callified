package api

import (
	"net/http"
	"strings"
)

func (s *Server) listTataAssignmentOrganizations(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	status := r.URL.Query().Get("status")
	before, limit, ok := superAdminOrganizationPage(r.URL.Query().Get("before"), r.URL.Query().Get("limit"))
	if !ok || len(search) > 200 || (status != "" && status != "all" && status != "assigned" && status != "unassigned") {
		writeError(w, 400, "invalid organization filters")
		return
	}
	options, err := s.db.ListTataAssignmentOrganizations(r.Context(), search, status, before, limit+1)
	if err != nil {
		s.logger.Sugar().Errorw("Tata organization list failed", "err", err)
		writeError(w, 500, "could not load organizations")
		return
	}
	var next int64
	if len(options) > limit {
		options = options[:limit]
		next = options[limit-1].ID
	}
	writeJSON(w, 200, map[string]any{"organizations": options, "next_before": next})
}
