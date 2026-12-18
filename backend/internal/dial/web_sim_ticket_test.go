package dial

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func TestWebSimTicketIdentityAndExpiry(t *testing.T) {
	const stream = "web_sim_api_test"
	ticket, err := WebSimTicket("secret", stream, 7, 9)
	require.NoError(t, err)
	claims, err := VerifyWebSimTicket("secret", ticket, stream)
	require.NoError(t, err)
	require.EqualValues(t, 7, claims.OrgID)
	require.EqualValues(t, 9, claims.UserID)
	_, err = VerifyWebSimTicket("secret", ticket, "web_sim_api_other")
	require.Error(t, err)
	_, err = VerifyWebSimTicket("wrong", ticket, stream)
	require.Error(t, err)
	for _, change := range []func(*WebSimTicketClaims){
		func(c *WebSimTicketClaims) { c.Kind = "monitor" },
		func(c *WebSimTicketClaims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute)) },
		func(c *WebSimTicketClaims) { c.ExpiresAt = nil },
		func(c *WebSimTicketClaims) { c.OrgID = 0 },
	} {
		altered := *claims
		change(&altered)
		bad, err := jwt.NewWithClaims(jwt.SigningMethodHS256, altered).SignedString([]byte("secret"))
		require.NoError(t, err)
		_, err = VerifyWebSimTicket("secret", bad, stream)
		require.Error(t, err)
	}
}
