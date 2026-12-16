package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/globussoft/callified-backend/internal/db"
)

// AdminSubscriptionRequest is the payload for creating/updating a subscription.
type AdminSubscriptionRequest struct {
	AdminEmail string    `json:"admin_email"`
	ExpiresAt  time.Time `json:"expires_at"`
	Plan       string    `json:"plan,omitempty"`
	IsActive   bool      `json:"is_active,omitempty"`
	Minutes    *int      `json:"minutes,omitempty"`
}

// AdminSubscriptionResponse is the payload returned for a subscription.
type AdminSubscriptionResponse struct {
	ID                  int64     `json:"id,omitempty"`
	AdminEmail          string    `json:"admin_email"`
	ExpiresAt           time.Time `json:"expires_at"`
	Plan                string    `json:"plan"`
	IsActive            bool      `json:"is_active"`
	Status              string    `json:"status"`
	MinutesAvailable    int       `json:"minutes_available"`
	LastLoginAt         string    `json:"last_login_at,omitempty"`
	OrgID               int64     `json:"org_id,omitempty"`
	AdminUserID         int64     `json:"admin_user_id,omitempty"`
	OwnerLinked         bool      `json:"owner_linked"`
	OwnerEmail          string    `json:"owner_email,omitempty"`
	BillingContactEmail string    `json:"billing_contact_email,omitempty"`
}

// isSuperAdmin checks whether the given email is the configured super-admin
// or has the SuperAdmin role in the DB.
func (s *Server) isSuperAdmin(email string) bool {
	if email == "" {
		return false
	}
	if s.cfg.SuperAdminEmail != "" && email == s.cfg.SuperAdminEmail {
		return true
	}
	if s.db != nil {
		if u, err := s.db.GetUserByEmail(email); err == nil && u != nil && u.Role == "SuperAdmin" {
			return true
		}
	}
	return false
}

// requireSuperAdmin gates an endpoint behind the configured super-admin email
// or a user whose DB role is "SuperAdmin". It revalidates the role from the DB
// so role changes take effect immediately.
func (s *Server) requireSuperAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		ac := getAuth(r)
		if s.isSuperAdmin(ac.Email) {
			next.ServeHTTP(w, r)
			return
		}
		writeError(w, http.StatusForbidden, "forbidden")
	})
}

// @Summary     List all subscriptions
// @Description Super-admin endpoint to fetch all admin subscriptions.
// @Tags        admin
// @Produce     json
// @Success     200   {array}   AdminSubscriptionResponse
// @Failure     403   {object}  ErrorResponse
// @Failure     500   {object}  ErrorResponse
// @Router      /api/admin/subscriptions [get]
func (s *Server) listAdminSubscriptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	search := strings.TrimSpace(q.Get("search"))
	page, limit := 1, 0
	if q.Has("page") {
		var err error
		page, err = strconv.Atoi(q.Get("page"))
		if err != nil || page < 1 || page > 10000 {
			writeError(w, http.StatusBadRequest, "invalid page")
			return
		}
		limit = 25
	}
	if len(search) > 200 {
		writeError(w, http.StatusBadRequest, "search is too long")
		return
	}
	fetchLimit := limit
	if limit > 0 {
		fetchLimit++
	}
	subs, err := s.db.ListAdminSubscriptions(search, fetchLimit, (page-1)*limit)
	if err != nil {
		s.logger.Sugar().Errorw("listAdminSubscriptions failed", "err", err)
		writeError(w, http.StatusInternalServerError, "failed to list subscriptions")
		return
	}

	hasNext := limit > 0 && len(subs) > limit
	if hasNext {
		subs = subs[:limit]
	}
	now := time.Now().UTC()
	resp := make([]AdminSubscriptionResponse, 0, len(subs))
	for _, sub := range subs {
		statusText := "active"
		if !sub.IsActive {
			statusText = "inactive"
		} else if sub.ExpiresAt.Before(now) || sub.ExpiresAt.Equal(now) {
			statusText = "expired"
		}
		if sub.OrgID == 0 {
			statusText = "unlinked"
		}
		resp = append(resp, AdminSubscriptionResponse{
			AdminEmail:          sub.AdminEmail,
			ExpiresAt:           sub.ExpiresAt,
			Plan:                sub.Plan,
			IsActive:            sub.IsActive,
			Status:              statusText,
			MinutesAvailable:    sub.Minutes,
			LastLoginAt:         sub.LastLoginAt,
			OrgID:               sub.OrgID,
			AdminUserID:         sub.AdminUserID,
			OwnerLinked:         sub.OwnerLinked,
			ID:                  sub.ID,
			OwnerEmail:          sub.OwnerEmail,
			BillingContactEmail: sub.BillingContactEmail,
		})
	}
	if limit > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"subscriptions": resp, "has_next": hasNext && page < 10000})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// @Summary     Create or update subscription
// @Description Super-admin endpoint to set or extend a subscription for an admin email.
// @Tags        admin
// @Accept      json
// @Produce     json
// @Param       body  body      AdminSubscriptionRequest  true  "Subscription payload"
// @Success     200   {object}  AdminSubscriptionResponse
// @Failure     400   {object}  ErrorResponse
// @Failure     403   {object}  ErrorResponse
// @Failure     500   {object}  ErrorResponse
// @Router      /api/admin/subscriptions [post]
func (s *Server) createOrUpdateSubscription(w http.ResponseWriter, r *http.Request) {
	var req AdminSubscriptionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.AdminEmail == "" {
		writeError(w, http.StatusBadRequest, "admin_email is required")
		return
	}
	if req.ExpiresAt.IsZero() {
		writeError(w, http.StatusBadRequest, "expires_at is required")
		return
	}
	req.Plan = strings.ToLower(strings.TrimSpace(req.Plan))

	var adminOrgID int64
	adminUser, err := s.db.GetUserByEmail(req.AdminEmail)
	if err != nil {
		s.logger.Sugar().Errorw("subscription admin lookup failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if adminUser != nil {
		adminOrgID = adminUser.OrgID
	}
	if req.Minutes != nil {
		if *req.Minutes < 0 || *req.Minutes > 1_000_000 {
			writeError(w, http.StatusBadRequest, "minutes must be between 0 and 1000000")
			return
		}
		if adminUser == nil || adminUser.OrgID <= 0 || adminUser.Role != db.RoleAdmin {
			writeError(w, http.StatusBadRequest, "admin user not found for minutes update")
			return
		}
	}

	savedPlan, err := s.db.SaveAuditedAdminSubscription(r.Context(), getAuth(r).UserID, adminOrgID, req.AdminEmail, req.ExpiresAt.UTC(), req.Plan, req.IsActive, req.Minutes)
	if err != nil {
		if errors.Is(err, db.ErrBillingOwnershipConflict) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		s.logger.Sugar().Errorw("createOrUpdateSubscription failed", "err", err, "email", req.AdminEmail)
		writeError(w, http.StatusInternalServerError, "failed to save subscription")
		return
	}

	statusText := "active"
	if !req.ExpiresAt.After(time.Now()) {
		statusText = "expired"
	} else if !req.IsActive {
		statusText = "inactive"
	}

	minutesAvailable, lastLoginAt := s.adminAccountActivity(req.AdminEmail)
	writeJSON(w, http.StatusOK, AdminSubscriptionResponse{
		AdminEmail:       req.AdminEmail,
		ExpiresAt:        req.ExpiresAt.UTC(),
		Plan:             savedPlan,
		IsActive:         req.IsActive,
		Status:           statusText,
		MinutesAvailable: minutesAvailable,
		LastLoginAt:      lastLoginAt,
	})
}

// @Summary     Get subscription
// @Description Super-admin endpoint to fetch a subscription by admin email.
// @Tags        admin
// @Produce     json
// @Param       email  path      string  true  "Admin email"
// @Success     200    {object}  AdminSubscriptionResponse
// @Failure     404    {object}  ErrorResponse
// @Failure     403    {object}  ErrorResponse
// @Router      /api/admin/subscriptions/{email} [get]
func (s *Server) getAdminSubscription(w http.ResponseWriter, r *http.Request) {
	email := r.PathValue("email")
	if email == "" {
		writeError(w, http.StatusBadRequest, "email is required")
		return
	}

	sub, err := s.db.GetAdminSubscriptionByEmail(email)
	if err != nil {
		s.logger.Sugar().Errorw("getSubscription failed", "err", err, "email", email)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if sub == nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}

	statusText := "active"
	now := time.Now().UTC()
	if !sub.IsActive {
		statusText = "inactive"
	} else if sub.ExpiresAt.Before(now) || sub.ExpiresAt.Equal(now) {
		statusText = "expired"
	}

	accountEmail := sub.OwnerEmail
	if accountEmail == "" && !sub.OwnerLinked {
		accountEmail = sub.AdminEmail
	}
	var minutesAvailable int
	var lastLoginAt string
	if accountEmail != "" {
		minutesAvailable, lastLoginAt = s.adminAccountActivity(accountEmail)
	}
	writeJSON(w, http.StatusOK, AdminSubscriptionResponse{
		ID:                  sub.ID,
		AdminEmail:          sub.AdminEmail,
		ExpiresAt:           sub.ExpiresAt,
		Plan:                sub.Plan,
		IsActive:            sub.IsActive,
		Status:              statusText,
		MinutesAvailable:    minutesAvailable,
		LastLoginAt:         lastLoginAt,
		OrgID:               sub.OrgID,
		AdminUserID:         sub.AdminUserID,
		OwnerLinked:         sub.OwnerLinked,
		OwnerEmail:          sub.OwnerEmail,
		BillingContactEmail: sub.BillingContactEmail,
	})
}

func (s *Server) adminAccountActivity(email string) (int, string) {
	adminUser, err := s.db.GetUserByEmail(email)
	if err != nil || adminUser == nil || adminUser.OrgID <= 0 {
		return 0, ""
	}
	if adminUser.Role != db.RoleAdmin {
		return 0, adminUser.LastLoginAt
	}
	credits, err := s.db.GetOrgCredit(adminUser.OrgID)
	if err != nil || credits == nil {
		return 0, adminUser.LastLoginAt
	}
	return credits.MinutesAvailable, adminUser.LastLoginAt
}

// subscriptionError is a structured error for subscription failures.
type subscriptionError struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	Plan         string `json:"plan,omitempty"`
	SupportEmail string `json:"support_email,omitempty"`
}

// checkSubscription validates the admin's subscription during login.
func (s *Server) checkSubscription(email string) (*subscriptionError, error) {
	status, err := s.db.ValidateAdminSubscription(email)
	if err != nil {
		return nil, err
	}
	return s.subscriptionErrorFromStatus(status), nil
}

func (s *Server) checkOrgSubscription(orgID int64) (*subscriptionError, error) {
	status, err := s.db.ValidateOrgAdminSubscription(orgID)
	if err != nil {
		return nil, err
	}
	return s.subscriptionErrorFromStatus(status), nil
}

func (s *Server) subscriptionErrorFromStatus(status *db.AdminSubscriptionStatus) *subscriptionError {
	support := s.cfg.SupportEmail
	if support == "" {
		support = "support@callified.ai"
	}
	if !status.Found {
		return &subscriptionError{
			Code:         "SUBSCRIPTION_NOT_FOUND",
			Message:      "No active subscription found for this account. Please contact support to activate your subscription.",
			SupportEmail: support,
		}
	}
	if status.Expired {
		return &subscriptionError{
			Code:         "SUBSCRIPTION_EXPIRED",
			Message:      "Your subscription expired on " + status.ExpiresAt.UTC().Format("2006-01-02") + ". Please renew to continue.",
			ExpiresAt:    status.ExpiresAt.UTC().Format(time.RFC3339),
			Plan:         status.Plan,
			SupportEmail: support,
		}
	}
	if !status.Active {
		return &subscriptionError{
			Code:         "SUBSCRIPTION_INACTIVE",
			Message:      "Your subscription is currently inactive. Please contact support.",
			Plan:         status.Plan,
			SupportEmail: support,
		}
	}
	return nil
}

// writeSubscriptionError sends a 403 response with subscription error details.
func (s *Server) writeSubscriptionError(w http.ResponseWriter, err *subscriptionError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":         err.Message,
		"code":          err.Code,
		"expires_at":    err.ExpiresAt,
		"plan":          err.Plan,
		"support_email": err.SupportEmail,
	})
}

// Ensure db package usage is referenced.
var _ = db.AdminSubscription{}
