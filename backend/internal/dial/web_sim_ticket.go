package dial

import (
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const WebSimTicketTTL = 2 * time.Minute

type WebSimTicketClaims struct {
	jwt.RegisteredClaims
	OrgID  int64  `json:"org_id"`
	UserID int64  `json:"user_id"`
	Kind   string `json:"kind"`
}

// WebSimTicket authorizes one API-created browser audio session, never a carrier call.
func WebSimTicket(secret, stream string, orgID, userID int64) (string, error) {
	if secret == "" || !strings.HasPrefix(stream, "web_sim_api_") || orgID <= 0 || userID <= 0 {
		return "", fmt.Errorf("invalid web-sim identity")
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, WebSimTicketClaims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: stream, ExpiresAt: jwt.NewNumericDate(time.Now().Add(WebSimTicketTTL))},
		OrgID:            orgID, UserID: userID, Kind: "web_sim",
	}).SignedString([]byte(secret))
}

func VerifyWebSimTicket(secret, token, stream string) (*WebSimTicketClaims, error) {
	claims := &WebSimTicketClaims{}
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return []byte(secret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil || secret == "" || claims.Kind != "web_sim" || claims.Subject != stream ||
		!strings.HasPrefix(stream, "web_sim_api_") || claims.OrgID <= 0 || claims.UserID <= 0 {
		return nil, fmt.Errorf("invalid web-sim ticket")
	}
	return claims, nil
}
