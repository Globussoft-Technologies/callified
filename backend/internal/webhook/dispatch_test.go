package webhook

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/globussoft/callified-backend/internal/db"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestDeliveryRetriesPreserveBodySignatureAndIdentity(t *testing.T) {
	var attempts atomic.Int32
	var bodies, signatures, identifiers []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		signatures = append(signatures, r.Header.Get("X-Callified-Signature"))
		identifiers = append(identifiers, r.Header.Get("X-Callified-Delivery-ID"))
		if attempts.Add(1) < 3 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	d := &Dispatcher{client: srv.Client(), log: zap.NewNop(), retryDelays: []time.Duration{0, 0}}
	d.deliver(db.Webhook{ID: 1, OrgID: 7, URL: srv.URL, SecretKey: "secret"}, "call.completed", map[string]string{"stream_sid": "web_sim_api_a", "summary": "Completed"})
	require.EqualValues(t, 3, attempts.Load())
	for i := range bodies {
		require.Equal(t, bodies[0], bodies[i])
		require.Equal(t, identifiers[0], identifiers[i])
		require.NotEmpty(t, identifiers[i])
		require.True(t, VerifySignature("secret", []byte(bodies[i]), signatures[i]))
	}
}

func TestDeliveryDoesNotRetryPermanentRejection(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { attempts.Add(1); w.WriteHeader(401) }))
	defer srv.Close()
	d := &Dispatcher{client: srv.Client(), log: zap.NewNop(), retryDelays: []time.Duration{0, 0}}
	d.deliver(db.Webhook{ID: 1, URL: srv.URL}, "call.completed", nil)
	require.EqualValues(t, 1, attempts.Load())
}
