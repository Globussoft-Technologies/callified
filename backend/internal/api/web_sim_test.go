package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/globussoft/callified-backend/internal/config"
	"github.com/globussoft/callified-backend/internal/db"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type memoryWebSimStore struct {
	sessions map[string]db.WebSimSession
	fail     bool
}

func TestWebSimResultRoutesAcceptPluralAndLegacySingular(t *testing.T) {
	store := &memoryWebSimStore{}
	require.NoError(t, store.CreateWebSimSession(context.Background(), db.WebSimSession{StreamSid: "web_sim_api_routes", OrgID: 10}))
	s := &Server{cfg: &config.Config{JWTSecret: "secret", SuperAdminEmail: "owner@example.com"}, webSimSessions: store, logger: zap.NewNop()}
	mux := http.NewServeMux()
	s.RegisterRoutes(mux)
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: "owner@example.com", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))}, OrgID: 10, Role: "Admin"}).SignedString([]byte("secret"))
	require.NoError(t, err)
	for _, suffix := range []string{"result", "results"} {
		r := httptest.NewRequest("GET", "/api/web-sim/web_sim_api_routes/"+suffix, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		require.Equal(t, 202, w.Code, w.Body.String())
	}
}

func (m *memoryWebSimStore) CreateWebSimSession(_ context.Context, s db.WebSimSession) error {
	if m.fail {
		return errors.New("store unavailable")
	}
	if m.sessions == nil {
		m.sessions = make(map[string]db.WebSimSession)
	}
	s.Status = "created"
	s.CreatedAt = time.Now()
	m.sessions[s.StreamSid] = s
	return nil
}

func (m *memoryWebSimStore) GetWebSimSession(_ context.Context, orgID int64, sid string) (*db.WebSimSession, error) {
	if m.fail {
		return nil, errors.New("store unavailable")
	}
	s, ok := m.sessions[sid]
	if !ok || s.OrgID != orgID {
		return nil, nil
	}
	return &s, nil
}

func TestWebSimResultIsExactSessionAndOrgScoped(t *testing.T) {
	store := &memoryWebSimStore{}
	result := db.WebSimResult{StreamSid: "web_sim_api_first", CampaignID: 7, Ready: true, Status: "completed", Summary: "First session", Transcript: json.RawMessage(`[{"role":"User","text":"Hello"}]`)}
	data, err := json.Marshal(result)
	require.NoError(t, err)
	require.NoError(t, store.CreateWebSimSession(context.Background(), db.WebSimSession{StreamSid: result.StreamSid, OrgID: 10, UserID: 42, CampaignID: 7}))
	session := store.sessions[result.StreamSid]
	session.Result = data
	session.Status = "completed"
	store.sessions[result.StreamSid] = session
	s := &Server{webSimSessions: store, cfg: &config.Config{}, logger: zap.NewNop()}
	for _, tc := range []struct {
		org  int64
		sid  string
		want int
	}{
		{10, result.StreamSid, 200}, {11, result.StreamSid, 404}, {10, "web_sim_api_second", 404},
	} {
		r := httptest.NewRequest("GET", "/api/web-sim/"+tc.sid+"/result", nil)
		r.SetPathValue("stream_sid", tc.sid)
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "apikey:test", OrgID: tc.org, Role: "Admin"}))
		w := httptest.NewRecorder()
		s.getWebSimResult(w, r)
		require.Equal(t, tc.want, w.Code, w.Body.String())
		if tc.want == 200 {
			var got db.WebSimResult
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			require.Equal(t, "First session", got.Summary)
			require.Equal(t, result.Transcript, got.Transcript)
		}
	}
}

func TestWebSimResultPendingAndExpired(t *testing.T) {
	store := &memoryWebSimStore{}
	require.NoError(t, store.CreateWebSimSession(context.Background(), db.WebSimSession{StreamSid: "web_sim_api_pending", OrgID: 10}))
	s := &Server{webSimSessions: store, cfg: &config.Config{}, logger: zap.NewNop()}
	for _, expired := range []bool{false, true} {
		if expired {
			v := store.sessions["web_sim_api_pending"]
			v.CreatedAt = time.Now().Add(-3 * time.Minute)
			store.sessions[v.StreamSid] = v
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("stream_sid", "web_sim_api_pending")
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "apikey:test", OrgID: 10}))
		w := httptest.NewRecorder()
		s.getWebSimResult(w, r)
		var got db.WebSimResult
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		if expired {
			require.Equal(t, 200, w.Code)
			require.Equal(t, "expired", got.Status)
		} else {
			require.Equal(t, 202, w.Code)
			require.Equal(t, "created", got.Status)
		}
		require.False(t, got.Ready)
	}
}
