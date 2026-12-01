package api

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/globussoft/callified-backend/internal/db"
)

func (s *Server) setSuperAdminOrganizationSuspension(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid organization ID")
		return
	}
	ac := getAuth(r)
	actor, err := s.db.GetUserByEmail(ac.Email)
	if err != nil || actor == nil || !actor.IsActive {
		writeError(w, http.StatusForbidden, "could not verify operator")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var body struct {
		Suspended *bool `json:"suspended"`
	}
	if err != nil || mediaType != "application/json" ||
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil || body.Suspended == nil {
		writeError(w, http.StatusBadRequest, "suspended must be a JSON boolean")
		return
	}
	if *body.Suspended && (id == ac.OrgID || id == actor.OrgID) {
		writeError(w, http.StatusConflict, "you cannot suspend your own organization")
		return
	}
	found, err := s.db.SetOrganizationSuspended(r.Context(), id, actor.ID, *body.Suspended)
	if errors.Is(err, db.ErrRetirementPending) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.logger.Sugar().Errorw("organization suspension change failed", "org_id", id, "err", err)
		writeError(w, http.StatusInternalServerError, "could not update organization status")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "organization not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"suspended": *body.Suspended})
}

func (s *Server) listSuperAdminOrganizations(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	search := strings.TrimSpace(q.Get("search"))
	before, limit, ok := superAdminOrganizationPage(q.Get("before"), q.Get("limit"))
	if !ok || len(search) > 200 {
		writeError(w, http.StatusBadRequest, "invalid organization filters")
		return
	}
	rows, err := s.db.ListSuperAdminOrganizations(r.Context(), search, before, limit+1)
	if err != nil {
		s.logger.Sugar().Errorw("superadmin organization list failed", "err", err)
		writeError(w, http.StatusInternalServerError, "could not load organizations")
		return
	}
	var next int64
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[limit-1].ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"organizations": rows, "next_before": next})
}

func superAdminOrganizationPage(rawBefore, rawLimit string) (int64, int, bool) {
	var before int64
	limit := 25
	if rawBefore != "" {
		var err error
		before, err = strconv.ParseInt(rawBefore, 10, 64)
		if err != nil || before < 1 {
			return 0, 0, false
		}
	}
	if rawLimit != "" {
		var err error
		limit, err = strconv.Atoi(rawLimit)
		if err != nil || limit < 1 || limit > 100 {
			return 0, 0, false
		}
	}
	return before, limit, true
}

func (s *Server) previewSuperAdminOrganizationDeletion(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := parseID(r, "id")
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid organization ID")
		return
	}
	p, err := s.db.PreviewOrganizationDeletion(r.Context(), id)
	if err == nil && p == nil {
		writeError(w, http.StatusNotFound, "organization not found")
		return
	}
	if err == nil {
		err = s.db.RecordOrganizationDeletionPreview(r.Context(), getAuth(r).UserID, id)
	}
	if err != nil {
		s.logger.Sugar().Errorw("superadmin deletion preview failed", "org_id", id, "err", err)
		writeError(w, http.StatusInternalServerError, "could not preview organization")
		return
	}
	writeJSON(w, http.StatusOK, p)
}
