package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/globussoft/callified-backend/internal/db"
)

func superAdminName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	return name, name != "" && utf8.RuneCountInString(name) <= 120 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func decodeSuperAdminBody(w http.ResponseWriter, r *http.Request, body any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(body) != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func (s *Server) writeSuperAdminLifecycleError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, db.ErrOrgNotFound), errors.Is(err, db.ErrAdminAccessNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, db.ErrAdminAccessProtected):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, db.ErrLastActiveTenantAdmin), errors.Is(err, db.ErrAdminBillingNeedsReview), errors.Is(err, db.ErrAdminPersonalAccounts):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, db.ErrPurgeApproval), errors.Is(err, db.ErrPurgeDataRemaining):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, db.ErrUsernameUnavailable), errors.Is(err, db.ErrOrgState), errors.Is(err, db.ErrOrgNameMismatch), errors.Is(err, db.ErrRetirementPending), errors.Is(err, db.ErrAdminInviteConflict), errors.Is(err, db.ErrBillingOwnershipConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, db.ErrAdminInviteCooldown):
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, err.Error())
	default:
		s.logger.Sugar().Errorw("superadmin lifecycle operation failed", "err", err)
		writeError(w, http.StatusInternalServerError, "could not complete request")
	}
	return true
}

func (s *Server) reconcileSuperAdminBilling(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	var body struct {
		OrgID    int64  `json:"org_id"`
		UserID   int64  `json:"admin_user_id"`
		Password string `json:"password"`
	}
	if !decodeSuperAdminBody(w, r, &body) {
		return
	}
	if err != nil || id <= 0 || body.OrgID <= 0 || body.UserID <= 0 || body.Password == "" {
		writeError(w, http.StatusBadRequest, "subscription, organization, admin and current password required")
		return
	}
	actor := s.verifySuperAdminPassword(w, r, body.Password)
	if actor == nil {
		return
	}
	if s.writeSuperAdminLifecycleError(w, s.db.ReconcileSubscriptionOwner(r.Context(), id, body.OrgID, body.UserID, actor.ID)) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"owner_linked": true})
}

func (s *Server) listSuperAdminAudit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	before, limit, ok := superAdminOrganizationPage(q.Get("before"), q.Get("limit"))
	category := q.Get("category")
	var orgID int64
	if raw := q.Get("org_id"); raw != "" {
		var err error
		orgID, err = strconv.ParseInt(raw, 10, 64)
		ok = ok && err == nil && orgID > 0
	}
	if !ok || (category != "" && category != "organization" && category != "admin" && category != "billing" && category != "tata") {
		writeError(w, http.StatusBadRequest, "invalid audit filters")
		return
	}
	events, err := s.db.ListSuperAdminAudit(r.Context(), orgID, before, category, limit+1)
	if s.writeSuperAdminLifecycleError(w, err) {
		return
	}
	var next int64
	if len(events) > limit {
		events = events[:limit]
		next = events[limit-1].ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "next_before": next})
}

func mustSuperAdminOrgID(w http.ResponseWriter, r *http.Request) int64 {
	id, err := parseID(r, "id")
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid organization ID")
		return 0
	}
	return id
}

func (s *Server) superAdminOrgProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := mustSuperAdminOrgID(w, r)
	if id == 0 {
		return
	}
	profile, err := s.db.GetSuperAdminOrgProfile(r.Context(), id)
	if s.writeSuperAdminLifecycleError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		*db.SuperAdminOrgProfile
		PurgeEnabled bool `json:"purge_enabled"`
	}{profile, s.cfg.SuperAdminEnableEmptyOrgPurge})
}

func (s *Server) purgeSuperAdminOrganization(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.SuperAdminEnableEmptyOrgPurge {
		writeError(w, http.StatusForbidden, "permanent deletion is disabled")
		return
	}
	id := mustSuperAdminOrgID(w, r)
	if id == 0 {
		return
	}
	var body struct {
		Name                      string `json:"name"`
		Password                  string `json:"password"`
		VerifiedExternalInventory bool   `json:"verified_external_inventory"`
	}
	if !decodeSuperAdminBody(w, r, &body) {
		return
	}
	if body.Name == "" || body.Password == "" || !body.VerifiedExternalInventory {
		writeError(w, http.StatusBadRequest, "organization name, current password and external inventory verification required")
		return
	}
	actor := s.verifySuperAdminPassword(w, r, body.Password)
	if actor == nil {
		return
	}
	if id == actor.OrgID || id == getAuth(r).OrgID {
		writeError(w, http.StatusConflict, "cannot delete your own organization")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if s.writeSuperAdminLifecycleError(w, s.db.PurgeEmptyRetiredOrganization(ctx, id, actor.ID, body.Name)) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) saveSuperAdminOrganization(w http.ResponseWriter, r *http.Request) {
	var id int64
	status := http.StatusCreated
	if r.Method == http.MethodPatch {
		id = mustSuperAdminOrgID(w, r)
		if id == 0 {
			return
		}
		status = http.StatusOK
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeSuperAdminBody(w, r, &body) {
		return
	}
	name, valid := superAdminName(body.Name)
	if !valid {
		writeError(w, http.StatusBadRequest, "valid organization name required")
		return
	}
	id, err := s.db.SaveSuperAdminOrganization(r.Context(), id, getAuth(r).UserID, name)
	if s.writeSuperAdminLifecycleError(w, err) {
		return
	}
	writeJSON(w, status, db.OrgRow{ID: id, Name: name})
}

func (s *Server) setSuperAdminRetirement(w http.ResponseWriter, r *http.Request) {
	id := mustSuperAdminOrgID(w, r)
	if id == 0 {
		return
	}
	var body struct {
		Name     string `json:"name"`
		Reason   string `json:"reason"`
		Password string `json:"password"`
		Request  *bool  `json:"request"`
	}
	if !decodeSuperAdminBody(w, r, &body) {
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if body.Request == nil || body.Name == "" || body.Password == "" || (*body.Request && reason == "") || utf8.RuneCountInString(reason) > 500 {
		writeError(w, http.StatusBadRequest, "confirmation name, current password and reason for retirement are required")
		return
	}
	actor := s.verifySuperAdminPassword(w, r, body.Password)
	if actor == nil {
		return
	}
	if id == actor.OrgID || id == getAuth(r).OrgID {
		writeError(w, http.StatusConflict, "cannot retire your own organization")
		return
	}
	if s.writeSuperAdminLifecycleError(w, s.db.SetOrganizationRetirement(r.Context(), id, actor.ID, body.Name, reason, *body.Request)) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"retiring": *body.Request, "suspended": true})
}

func (s *Server) inviteSuperAdminTenantAdmin(w http.ResponseWriter, r *http.Request) {
	id := mustSuperAdminOrgID(w, r)
	if id == 0 {
		return
	}
	var body struct {
		Name           string `json:"name"`
		Username       string `json:"username"`
		Email          string `json:"email"`
		Password       string `json:"password"`
		SendInvitation *bool  `json:"send_invitation"`
		AdminPassword  string `json:"admin_password"`
	}
	if !decodeSuperAdminBody(w, r, &body) {
		return
	}
	body.Username = db.NormalizeUsername(body.Username)
	if body.Username != "" && !db.ValidUsername(body.Username) {
		writeError(w, 400, "If provided, username must be unique: 3–32 characters, starting with a letter, using letters, numbers, dots, underscores or hyphens.")
		return
	}
	name, valid := superAdminName(body.Name)
	addr := strings.TrimSpace(body.Email)
	parsed, err := mail.ParseAddress(addr)
	if !valid || err != nil || parsed.Address != addr || len(addr) > 254 || body.Password == "" {
		writeError(w, http.StatusBadRequest, "valid name, email and current password required")
		return
	}
	actor := s.verifySuperAdminPassword(w, r, body.Password)
	if actor == nil {
		return
	}
	if strings.EqualFold(addr, s.cfg.SuperAdminEmail) {
		writeError(w, http.StatusForbidden, "protected administrator")
		return
	}
	if body.SendInvitation != nil && !*body.SendInvitation {
		if body.AdminPassword == "" {
			writeError(w, http.StatusBadRequest, "new admin password required")
			return
		}
		if msg := s.validatePasswordStrong(r.Context(), body.AdminPassword); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		hash, err := db.HashPassword(body.AdminPassword)
		if s.writeSuperAdminLifecycleError(w, err) {
			return
		}
		userID, err := s.db.CreateSuperAdminTenantAdmin(r.Context(), id, actor.ID, strings.ToLower(addr), name, hash, body.Username)
		if s.writeSuperAdminLifecycleError(w, err) {
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": userID, "invite_sent": false})
		return
	}
	appURL, err := url.Parse(s.cfg.AppURL)
	if !s.emailSvc.Configured() || err != nil || appURL.Host == "" || appURL.User != nil || (appURL.Scheme != "https" && appURL.Scheme != "http") {
		writeError(w, http.StatusServiceUnavailable, "invite email is unavailable")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); s.writeSuperAdminLifecycleError(w, err) {
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	org, err := s.db.IssueSuperAdminTenantInvite(r.Context(), id, actor.ID, strings.ToLower(addr), name, token, body.Username)
	if s.writeSuperAdminLifecycleError(w, err) {
		return
	}
	link := appURL.JoinPath("accept-invite")
	link.RawQuery, link.Fragment = url.Values{"token": {token}}.Encode(), ""
	if err := s.emailSvc.SendTeamInvite(addr, name, actor.FullName, org, link.String(), 48); err != nil {
		s.logger.Sugar().Warnw("superadmin invite delivery failed", "org_id", id, "err", err)
		writeError(w, http.StatusServiceUnavailable, "could not deliver invite; you can resend it in one minute")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"invite_sent": true})
}
