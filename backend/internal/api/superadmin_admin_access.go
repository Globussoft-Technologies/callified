package api

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/globussoft/callified-backend/internal/db"
)

func (s *Server) listSuperAdminTenantAdmins(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	orgID, err := parseID(r, "id")
	if err != nil || orgID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid organization ID")
		return
	}
	admins, err := s.db.ListActiveTenantAdmins(r.Context(), orgID)
	if err != nil {
		s.logger.Sugar().Errorw("superadmin admin list failed", "org_id", orgID, "err", err)
		writeError(w, http.StatusInternalServerError, "could not list organization admins")
		return
	}
	writeJSON(w, http.StatusOK, admins)
}

func (s *Server) manageSuperAdminTenantAdmin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	orgID, orgErr := parseID(r, "id")
	userID, userErr := strconv.ParseInt(r.PathValue("user_id"), 10, 64)
	if orgErr != nil || userErr != nil || orgID <= 0 || userID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid organization or user ID")
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var body struct {
		Password           string `json:"password"`
		ReplacementAdminID int64  `json:"replacement_admin_id"`
		Name               string `json:"name"`
	}
	if err != nil || media != "application/json" ||
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body) != nil || body.Password == "" {
		writeError(w, http.StatusBadRequest, "current password required")
		return
	}
	actor := s.verifySuperAdminPassword(w, r, body.Password)
	if actor == nil {
		return
	}
	if r.Pattern == "DELETE /api/admin/organizations/{id}/admins/{user_id}" {
		if s.writeSuperAdminLifecycleError(w, s.db.DeleteTenantAdmin(r.Context(), orgID, userID, actor.ID, s.cfg.SuperAdminEmail)) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"admin_deleted": true})
		return
	}
	switch r.Pattern {
	case "POST /api/admin/organizations/{id}/admins/{user_id}/restore-access",
		"POST /api/admin/organizations/{id}/admins/{user_id}/revoke-sessions":
		restore := strings.HasSuffix(r.Pattern, "/restore-access")
		if s.writeSuperAdminLifecycleError(w, s.db.ManageTenantAdminSession(r.Context(), orgID, userID, actor.ID, s.cfg.SuperAdminEmail, restore)) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"access_restored": restore, "sessions_revoked": true})
		return
	}
	if r.Pattern == "PATCH /api/admin/organizations/{id}/admins/{user_id}" {
		name, ok := superAdminName(body.Name)
		if !ok {
			writeError(w, http.StatusBadRequest, "valid display name required")
			return
		}
		err := s.db.RenameSuperAdminTenantAdmin(r.Context(), orgID, userID, actor.ID, s.cfg.SuperAdminEmail, name)
		if s.writeSuperAdminLifecycleError(w, err) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"name": name})
		return
	}
	if r.Pattern == "POST /api/admin/organizations/{id}/admins/{user_id}/send-password-reset" {
		err := s.sendPasswordReset(r.Context(), userID, &db.AdminResetRequest{
			OrgID: orgID, ActorID: actor.ID, ProtectedEmail: s.cfg.SuperAdminEmail,
		})
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, map[string]bool{"reset_link_sent": true})
		case errors.Is(err, db.ErrResetUnavailable):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, db.ErrAdminAccessProtected):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, db.ErrResetCooldown):
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, err.Error())
		default:
			s.logger.Sugar().Warnw("superadmin reset link request failed", "org_id", orgID, "user_id", userID, "err", err)
			writeError(w, http.StatusServiceUnavailable, "could not send password reset email")
		}
		return
	}
	if r.Pattern == "POST /api/admin/organizations/{id}/admins/{user_id}/transfer-billing" {
		if body.ReplacementAdminID <= 0 {
			writeError(w, http.StatusBadRequest, "replacement admin required")
			return
		}
		err = s.db.TransferTenantAdminSubscription(r.Context(), orgID, userID, body.ReplacementAdminID, actor.ID)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, map[string]bool{"billing_transferred": true})
		case errors.Is(err, db.ErrAdminAccessNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, db.ErrBillingRecipientHasPlan), errors.Is(err, db.ErrBillingPlanNotActive), errors.Is(err, db.ErrBillingSameAdmin):
			writeError(w, http.StatusConflict, err.Error())
		default:
			s.logger.Sugar().Errorw("superadmin billing transfer failed", "org_id", orgID, "user_id", userID, "err", err)
			writeError(w, http.StatusInternalServerError, "could not transfer billing")
		}
		return
	}
	err = s.db.RevokeTenantAdminAccess(r.Context(), orgID, userID, actor.ID, s.cfg.SuperAdminEmail)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]bool{"access_revoked": true})
	case errors.Is(err, db.ErrAdminAccessNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, db.ErrAdminAccessProtected):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, db.ErrLastActiveTenantAdmin), errors.Is(err, db.ErrAdminBillingNeedsReview):
		writeError(w, http.StatusConflict, err.Error())
	default:
		s.logger.Sugar().Errorw("superadmin admin access revocation failed", "org_id", orgID, "user_id", userID, "err", err)
		writeError(w, http.StatusInternalServerError, "could not revoke admin access")
	}
}

func (s *Server) verifySuperAdminPassword(w http.ResponseWriter, r *http.Request, password string) *db.User {
	ac := getAuth(r)
	now, ip := time.Now(), s.loginClientIP(r)
	if retry, blocked := s.loginLimiter.check(ip, ac.Email, now); blocked {
		writeLoginRateLimitError(w, retry)
		return nil
	}
	actor, err := s.db.GetUserByEmail(ac.Email)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "could not verify operator")
		return nil
	}
	if actor == nil || !actor.IsActive || actor.ID != ac.UserID || !db.CheckPassword(password, actor.PasswordHash) {
		if retry := s.loginLimiter.registerFailure(ip, ac.Email, now); retry > 0 {
			writeLoginRateLimitError(w, retry)
			return nil
		}
		writeError(w, http.StatusForbidden, "current password is incorrect")
		return nil
	}
	s.loginLimiter.reset(ip, ac.Email)
	return actor
}
