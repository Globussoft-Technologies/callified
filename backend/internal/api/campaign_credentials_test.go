package api

import (
	"encoding/json"
	"github.com/globussoft/callified-backend/internal/db"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestCampaignCredentialViewDoesNotExposeCentralSecrets(t *testing.T) {
	original := db.ExotelCreds{Provider: "tata", AccountID: 7, APIKey: "synthetic-key", APIToken: "synthetic-token", APISecret: "synthetic-secret", AccountSID: "synthetic-sid", CallerID: "synthetic-number", AppID: "synthetic-agent"}
	visible := campaignCredentialView(original, true)
	raw, err := json.Marshal(visible)
	require.NoError(t, err)
	for _, secret := range []string{original.APIKey, original.APIToken, original.APISecret, original.AccountSID} {
		require.NotContains(t, string(raw), secret)
	}
	require.Equal(t, original.CallerID, visible.CallerID)
	require.Equal(t, original.AppID, visible.AppID)
	require.Equal(t, original, campaignCredentialView(original, false))
	require.Equal(t, "synthetic-key", original.APIKey, "view must not mutate server-side credentials")
}
