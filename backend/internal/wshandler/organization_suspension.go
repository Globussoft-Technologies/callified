package wshandler

import "net/http"

func (h *Handler) allowOrganizationSocket(w http.ResponseWriter, r *http.Request, orgID int64) bool {
	if h.organizationSuspended == nil || orgID <= 0 {
		http.Error(w, "organization status unavailable", http.StatusServiceUnavailable)
		return false
	}
	suspended, err := h.organizationSuspended(r.Context(), orgID)
	if err != nil {
		http.Error(w, "organization status unavailable", http.StatusServiceUnavailable)
		return false
	}
	if suspended {
		http.Error(w, "organization suspended", http.StatusForbidden)
		return false
	}
	return true
}
