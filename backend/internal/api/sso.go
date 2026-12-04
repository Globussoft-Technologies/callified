package api

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/globussoft/callified-backend/internal/db"
	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/zap"
)

// ── SSO (JWT-based trusted-issuer flow) ──────────────────────────────────────
//
// External system mints a JWT signed with either:
//
//	• RS256 — issuer holds the private key, we hold the public key (recommended)
//	• HS256 — both sides share a secret (simpler, less safe across orgs)
//
// Required claims:
//
//	sub    — stable user identifier in the issuer's system (e.g. "emp-12345")
//	email  — used to find/create the user in Callified
//	exp    — unix-seconds expiry, validated by jwt lib
//	iat    — unix-seconds issued-at
//
// Optional but useful:
//
//	iss    — validated against cfg.SSOIssuer when set
//	aud    — validated against cfg.SSOAudience when set
//	role   — "Admin" or "Agent"; defaults to "Agent" on JIT-create
//	org_id — int; required when JIT-creating a brand new user (we won't
//	         guess which org a stranger belongs to)
//	name   — display name for JIT-create
//
// Flow:
//
//	1. Browser hits GET /api/auth/sso/jwt?token=<jwt>&redirect=/crm
//	2. Verify signature + claims
//	3. Find user by email; JIT-create if missing (org_id required)
//	4. Mint our own internal JWT (same shape login uses, role embedded)
//	5. 302 to <FrontendURL>/sso/return?token=<our-jwt>&next=<redirect>
//
// The frontend's /sso/return page reads ?token=, exchanges it for an
// HttpOnly session cookie via /api/auth/session, fetches /api/auth/me, and
// navigates to ?next=. Same UX as the regular login flow once we hand off
// the token.

// ssoClaims is the JWT envelope we accept from the external issuer. Inline
// jwt.RegisteredClaims gives us automatic exp/nbf/iat validation.
type ssoClaims struct {
	jwt.RegisteredClaims
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  string `json:"role"`
	OrgID int64  `json:"org_id"`
}

// GET /api/auth/sso/jwt
// @Summary     SSO JWT login
// @Description Accepts a signed JWT from a trusted issuer, resolves or JIT-creates the user, and redirects to the frontend with a Callified session token.
// @Tags        auth
// @Param       token     query  string  true   "Signed JWT from issuer"
// @Param       redirect  query  string  false  "Redirect path after login (default: /crm)"
// @Success     302  "Redirect to frontend with session token"
// @Failure     400  {object}  ErrorResponse
// @Failure     401  {object}  ErrorResponse
// @Failure     503  {object}  ErrorResponse
// @Router      /api/auth/sso/jwt [get]
func (s *Server) ssoJWT(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("token"))
	next := r.URL.Query().Get("redirect")
	if next == "" {
		next = "/crm"
	}

	if raw == "" {
		s.ssoFail(w, r, next, "missing_token", http.StatusBadRequest)
		return
	}

	// 1. Pick verification key based on which env var is set. Verify the
	//    token and parse the claims. Default jwt.ParseWithClaims validates
	//    exp/nbf/iat; iss/aud are validated below.
	keyfunc, alg, err := s.ssoKeyfunc()
	if err != nil {
		s.logger.Sugar().Warnw("ssoJWT: not configured", "err", err)
		writeError(w, http.StatusServiceUnavailable, "sso not configured")
		return
	}

	claims := &ssoClaims{}
	tok, err := jwt.ParseWithClaims(raw, claims, keyfunc,
		jwt.WithValidMethods([]string{alg}),
		jwt.WithLeeway(30*time.Second),
	)
	if err != nil || !tok.Valid {
		s.logger.Sugar().Infow("ssoJWT: invalid token", "err", err)
		s.ssoFail(w, r, next, "invalid_token", http.StatusUnauthorized)
		return
	}

	// 2. Validate iss / aud when configured. The lib has helpers for these
	//    via ParserOption, but we want to log which check failed for ops
	//    visibility, so do it manually.
	if want := s.cfg.SSOIssuer; want != "" && claims.Issuer != want {
		s.logger.Sugar().Infow("ssoJWT: issuer mismatch", "want", want, "got", claims.Issuer)
		s.ssoFail(w, r, next, "untrusted_issuer", http.StatusUnauthorized)
		return
	}
	if want := s.cfg.SSOAudience; want != "" && !audienceContains(claims.Audience, want) {
		s.logger.Sugar().Infow("ssoJWT: audience mismatch", "want", want, "got", claims.Audience)
		s.ssoFail(w, r, next, "wrong_audience", http.StatusUnauthorized)
		return
	}

	email := strings.TrimSpace(strings.ToLower(claims.Email))
	if email == "" {
		s.ssoFail(w, r, next, "missing_email", http.StatusBadRequest)
		return
	}

	// 3. Find existing user. If missing, JIT-create.
	//    For new users we accept either an explicit org_id claim OR fall back
	//    to resolving/creating an org from the email domain. Existing users
	//    are never moved between orgs via SSO.
	claimRole := s.normalizeRole(claims.Role)
	claimOrg := s.remapOrgID(claims.OrgID)

	user, err := s.db.GetUserByEmail(email)
	if err != nil {
		s.logger.Sugar().Errorw("ssoJWT: GetUserByEmail", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if user == nil {
		resolvedOrg, err := s.resolveSSOOrg(claimOrg, email)
		if err != nil {
			s.logger.Sugar().Errorw("ssoJWT: resolveSSOOrg failed", "err", err, "email", email)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if resolvedOrg <= 0 {
			s.ssoFail(w, r, next, "org_required_for_jit_create", http.StatusForbidden)
			return
		}
		if !s.allowOrganizationRequest(w, r, resolvedOrg) {
			return
		}
		uid, err := s.db.CreateUser(email, "", strings.TrimSpace(claims.Name), claimRole, resolvedOrg)
		if err != nil {
			s.logger.Sugar().Errorw("ssoJWT: CreateUser failed", "err", err, "email", email)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		s.logger.Sugar().Infow("ssoJWT: JIT-created user",
			"id", uid, "email", email, "role", claimRole, "org", resolvedOrg,
			"raw_role", claims.Role, "raw_org", claims.OrgID)
		user, err = s.db.GetUserByEmail(email)
		if err != nil || user == nil {
			s.logger.Sugar().Errorw("ssoJWT: post-create lookup failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	} else {
		if !user.IsActive {
			s.ssoFail(w, r, next, "account_disabled", http.StatusForbidden)
			return
		}
		if !s.allowOrganizationRequest(w, r, user.OrgID) {
			return
		}
		// Existing user: re-sync role from the JWT each login. Never move an
		// existing user to a different org via SSO — a misissued JWT with the
		// wrong org_id would otherwise expose another tenant's campaigns/leads.
		if claimRole != "" && claimRole != user.Role {
			var err error
			if user.OrgID > 0 {
				err = s.db.UpdateUserRoleInOrg(user.ID, user.OrgID, claimRole)
			} else {
				err = s.db.UpdateUserRole(user.ID, claimRole)
			}
			if errors.Is(err, db.ErrAdminAccessProtected) {
				s.ssoFail(w, r, next, "account_disabled", http.StatusForbidden)
				return
			}
			if err != nil {
				s.logger.Sugar().Warnw("ssoJWT: UpdateUserRole failed",
					"err", err, "user_id", user.ID, "email", email)
			} else {
				s.logger.Sugar().Infow("ssoJWT: synced role from JWT",
					"user_id", user.ID, "email", email,
					"from_role", user.Role, "to_role", claimRole)
				user.Role = claimRole
			}
		}
	}

	// 4. Mint our own JWT (same shape the regular login mints — role
	//    embedded so requireRole middleware works without a DB roundtrip).
	out, err := s.mintToken(*user)
	if err != nil {
		s.logger.Sugar().Errorw("ssoJWT: mintToken failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	// 5. Redirect the browser into the SPA with the token. /sso/return is a
	//    public route in App.jsx that exchanges it for a secure cookie,
	//    fetches /auth/me, then navigates to ?next=.
	dst := s.cfg.FrontendURL + "/sso/return?token=" + url.QueryEscape(out) +
		"&next=" + url.QueryEscape(next)
	http.Redirect(w, r, dst, http.StatusFound)
}

// ssoKeyfunc returns the jwt key-resolver paired with the algorithm we
// expect, based on which SSO env var is configured. Public-key beats
// shared-secret so an operator can roll out RS256 by adding the PEM without
// having to remove the legacy HS256 secret atomically.
func (s *Server) ssoKeyfunc() (jwt.Keyfunc, string, error) {
	if pemStr := strings.TrimSpace(s.cfg.SSOPublicKeyPEM); pemStr != "" {
		block, _ := pem.Decode([]byte(pemStr))
		if block == nil {
			return nil, "", errors.New("SSO_PUBLIC_KEY_PEM: not a PEM block")
		}
		var pub *rsa.PublicKey
		if k, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
			rsaKey, ok := k.(*rsa.PublicKey)
			if !ok {
				return nil, "", errors.New("SSO public key: not RSA")
			}
			pub = rsaKey
		} else if k, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
			pub = k
		} else {
			return nil, "", fmt.Errorf("SSO public key parse: %w", err)
		}
		return func(*jwt.Token) (any, error) { return pub, nil }, "RS256", nil
	}
	if secret := s.cfg.SSOSharedSecret; secret != "" {
		return func(*jwt.Token) (any, error) { return []byte(secret), nil }, "HS256", nil
	}
	return nil, "", errors.New("set SSO_SHARED_SECRET or SSO_PUBLIC_KEY_PEM")
}

// ssoFail redirects back to the frontend with ?error=<code> so the SPA can
// render a friendly message rather than dumping a 401 JSON payload to the
// user. Keeps the failure UX uniform with the success path.
func (s *Server) ssoFail(w http.ResponseWriter, r *http.Request, next, code string, statusOnFallback int) {
	if s.cfg.FrontendURL == "" {
		writeError(w, statusOnFallback, code)
		return
	}
	dst := s.cfg.FrontendURL + "/sso/return?error=" + url.QueryEscape(code) +
		"&next=" + url.QueryEscape(next)
	_ = zap.String // silence unused import lint when logger sugaring not used here
	http.Redirect(w, r, dst, http.StatusFound)
}

// ── Permanent SSO via API Key ─────────────────────────────────────────────────
//
// GET /api/auth/sso/api-key?api_key=<key>&redirect=/crm
//   Browser flow: validates key → finds org Admin → mints JWT → redirects SPA.
//   Embed this URL in any external app for a permanent, revokable login link.
//
// GET /api/auth/token?api_key=<key>
//   JSON flow: returns {"token":"<jwt>"} for machine-to-machine callers.

func (s *Server) ssoAPIKey(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("api_key"))
	next := r.URL.Query().Get("redirect")
	if next == "" {
		next = "/crm"
	}
	if raw == "" {
		s.ssoFail(w, r, next, "missing_api_key", http.StatusBadRequest)
		return
	}
	token, err := s.mintTokenFromAPIKey(r.Context(), raw)
	if err != nil {
		s.logger.Sugar().Infow("ssoAPIKey: rejected", "err", err)
		s.ssoFail(w, r, next, "invalid_api_key", http.StatusUnauthorized)
		return
	}
	dst := s.cfg.FrontendURL + "/sso/return?token=" + url.QueryEscape(token) +
		"&next=" + url.QueryEscape(next)
	http.Redirect(w, r, dst, http.StatusFound)
}

func (s *Server) apiKeyToken(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("api_key"))
	if raw == "" {
		writeError(w, http.StatusBadRequest, "api_key required")
		return
	}
	token, err := s.mintTokenFromAPIKey(r.Context(), raw)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid or revoked api key")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (s *Server) mintTokenFromAPIKey(ctx context.Context, rawKey string) (string, error) {
	sum := sha256.Sum256([]byte(rawKey))
	hashed := hex.EncodeToString(sum[:])

	k, err := s.db.GetAPIKeyByHash(hashed)
	if err != nil {
		return "", fmt.Errorf("db: %w", err)
	}
	if k == nil {
		return "", errors.New("unknown key")
	}
	if !k.IsActive {
		return "", errors.New("key revoked")
	}
	suspended, err := s.db.IsOrganizationSuspended(ctx, k.OrgID)
	if err != nil || suspended {
		return "", errors.New("organization unavailable")
	}

	members, err := s.db.GetTeamMembers(k.OrgID)
	if err != nil || len(members) == 0 {
		return "", fmt.Errorf("no users for org %d", k.OrgID)
	}
	for _, m := range members {
		if m.Role != "Admin" || !m.IsActive {
			continue
		}
		user, err := s.db.GetUserByEmail(m.Email)
		if err != nil {
			return "", err
		}
		if user == nil || user.ID != m.ID || user.OrgID != k.OrgID || !user.IsActive || user.Role != "Admin" {
			continue
		}
		go s.db.TouchAPIKey(k.ID)
		return s.mintToken(*user)
	}
	return "", errors.New("no active organization admin")
}

func (s *Server) normalizeRole(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	switch r {
	case "admin":
		return "Admin"
	case "agent":
		return "Agent"
	case "executive", "viewer":
		return "Executive"
	}
	fallback := strings.TrimSpace(s.cfg.SSODefaultRole)
	if fallback == "" {
		return "Agent"
	}
	switch strings.ToLower(fallback) {
	case "admin":
		return "Admin"
	case "executive", "viewer":
		return "Executive"
	}
	return "Agent"
}

func (s *Server) remapOrgID(in int64) int64 {
	raw := strings.TrimSpace(s.cfg.SSOOrgRemap)
	if raw == "" || in <= 0 {
		return in
	}
	for _, pair := range strings.Split(raw, ",") {
		fromStr, toStr, ok := strings.Cut(strings.TrimSpace(pair), ":")
		if !ok {
			continue
		}
		var from, to int64
		if _, err := fmt.Sscanf(strings.TrimSpace(fromStr), "%d", &from); err != nil {
			continue
		}
		if _, err := fmt.Sscanf(strings.TrimSpace(toStr), "%d", &to); err != nil {
			continue
		}
		if from == in {
			return to
		}
	}
	return in
}

// resolveSSOOrg picks the org for a new SSO user. Explicit org_id claim wins,
// but the org must exist — a misissued JWT cannot auto-provision into an
// arbitrary tenant.
func (s *Server) resolveSSOOrg(claimOrg int64, email string) (int64, error) {
	if claimOrg > 0 {
		org, err := s.db.GetOrganizationByID(claimOrg)
		if err != nil {
			return 0, err
		}
		if org == nil {
			return 0, nil
		}
		return claimOrg, nil
	}
	domain := emailDomain(email)
	if domain == "" {
		return 0, nil
	}
	org, err := s.db.GetOrganizationByDomain(domain)
	if err != nil {
		return 0, err
	}
	if org != nil {
		return org.ID, nil
	}
	// No org with this domain yet — create one so the tenant is isolated.
	orgName := strings.Title(strings.Split(domain, ".")[0]) + " Organization"
	return s.db.CreateOrganizationWithDomain(orgName, domain)
}

// emailDomain returns the domain part of an email address, lowercased.
func emailDomain(email string) string {
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(email[at+1:]))
}

// audienceContains returns true if want appears anywhere in aud. JWT's "aud"
// claim is technically a string-or-array; the jwt-go lib normalises both
// shapes into ClaimStrings so a simple slice scan covers both.
func audienceContains(aud jwt.ClaimStrings, want string) bool {
	for _, a := range aud {
		if a == want {
			return true
		}
	}
	return false
}
