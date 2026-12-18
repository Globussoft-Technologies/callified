package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/globussoft/callified-backend/internal/db"
)

const tataConfigurePermission = "provider_accounts.tata_outbound"

func isTataProvider(provider string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	return provider == "tata" || provider == "smartflo" || provider == "tata_tele"
}
func isTataOutgoing(provider, direction string) bool {
	return isTataProvider(provider) && normalizeProviderDirection(direction) != "inbound"
}
func centralTataRequest(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/admin/tata-accounts")
}

func (s *Server) requireProviderManagement(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if !s.isSuperAdmin(getAuth(r).Email) && !s.isAdminLike(getAuth(r).Email) {
			writeError(w, 403, "forbidden")
			return
		}
		if !s.requireAnyPermission(w, r, "provider_accounts.global", tataConfigurePermission) {
			return
		}
		next(w, r)
	})
}

// Always resolve the owning organization on the server. Only the Superadmin
// routes may configure central inventory, even after it has been assigned.
func (s *Server) configurableProviderAccount(w http.ResponseWriter, r *http.Request, id int64) *db.OrgExotelAccount {
	var a *db.OrgExotelAccount
	var err error
	if centralTataRequest(r) {
		if !s.isSuperAdmin(getAuth(r).Email) {
			writeError(w, 403, "forbidden")
			return nil
		}
		a, err = s.db.GetCentralTataAccount(id)
	} else {
		a, err = s.db.GetOrgExotelAccountByID(id, getAuth(r).OrgID)
	}
	if err != nil {
		writeError(w, 500, "could not load provider account")
		return nil
	}
	if a == nil {
		writeError(w, 404, "provider account not found")
		return nil
	}
	if a.IsCentral && !centralTataRequest(r) {
		writeError(w, 403, "central Tata accounts are configured by superadmin")
		return nil
	}
	if !s.requireProviderConfiguration(w, r, a.Provider, a.Direction) {
		return nil
	}
	return a
}

func (s *Server) requireProviderConfiguration(w http.ResponseWriter, r *http.Request, provider, direction string) bool {
	if centralTataRequest(r) && (!s.isSuperAdmin(getAuth(r).Email) || !isTataOutgoing(provider, direction)) {
		writeError(w, 403, "only outgoing Tata accounts are supported in the central pool")
		return false
	}
	key := "provider_accounts.global"
	if isTataOutgoing(provider, direction) {
		key = tataConfigurePermission
	}
	return s.requirePermission(w, r, key)
}

func (s *Server) tataOrganizationSetupLock(w http.ResponseWriter, r *http.Request) {
	if !s.isSuperAdmin(getAuth(r).Email) {
		writeError(w, 403, "forbidden")
		return
	}
	orgID, err := parseID(r, "id")
	if err != nil || orgID <= 0 {
		writeError(w, 400, "invalid organization ID")
		return
	}
	var body struct {
		Locked *bool `json:"locked"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || body.Locked == nil {
		writeError(w, 400, "locked must be a boolean")
		return
	}
	err = s.db.SetTataSetupLocked(r.Context(), getAuth(r).UserID, orgID, *body.Locked)
	if errors.Is(err, db.ErrTataAccountUnavailable) {
		writeError(w, 404, "organization not found")
		return
	}
	if err != nil {
		s.logger.Sugar().Errorw("Tata setup lock update failed", "org_id", orgID, "err", err)
		writeError(w, 500, "could not update Tata setup access")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]bool{"locked": *body.Locked})
}

func (s *Server) tataOrganizationAccounts(w http.ResponseWriter, r *http.Request) {
	if !s.isSuperAdmin(getAuth(r).Email) {
		writeError(w, 403, "forbidden")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	orgID, err := parseID(r, "id")
	if err != nil || orgID <= 0 {
		writeError(w, 400, "invalid organization ID")
		return
	}
	if r.Method == http.MethodGet {
		choices, err := s.db.TataOrganizationAccountChoices(r.Context(), orgID)
		if err != nil {
			if errors.Is(err, db.ErrTataAccountUnavailable) {
				writeError(w, 404, err.Error())
			} else {
				writeError(w, 500, "could not load Tata accounts")
			}
			return
		}
		writeJSON(w, 200, map[string]any{"accounts": choices})
		return
	}
	var body struct {
		AccountIDs  *[]int64 `json:"account_ids"`
		ExpectedIDs *[]int64 `json:"expected_account_ids"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || body.AccountIDs == nil || body.ExpectedIDs == nil {
		writeError(w, 400, "account_ids and expected_account_ids must be arrays")
		return
	}
	err = s.db.SetTataOrganizationAccounts(r.Context(), getAuth(r).UserID, orgID, *body.AccountIDs, *body.ExpectedIDs)
	switch {
	case errors.Is(err, db.ErrTataAccountUnavailable):
		writeError(w, 404, err.Error())
	case errors.Is(err, db.ErrTataInvalidAccounts):
		writeError(w, 400, err.Error())
	case errors.Is(err, db.ErrTataAssignmentsChanged):
		writeError(w, 409, err.Error())
	case err != nil:
		s.logger.Sugar().Errorw("Tata assignments failed", "org_id", orgID, "err", err)
		writeError(w, 500, "could not apply Tata accounts")
	default:
		writeJSON(w, 200, map[string]bool{"saved": true})
	}
}
