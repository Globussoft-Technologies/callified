package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/globussoft/callified-backend/internal/config"
	"github.com/globussoft/callified-backend/internal/dial"
	rstore "github.com/globussoft/callified-backend/internal/redis"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestManualWebSimSessionsAreIsolatedAndSigned(t *testing.T) {
	log := zap.NewNop()
	s := &Server{cfg: &config.Config{JWTSecret: "secret", SuperAdminEmail: "owner@example.com"}, store: rstore.New("", log), logger: log}
	s.webSimSessions = &memoryWebSimStore{}
	var streams []string
	for _, orgID := range []int64{7, 8} {
		r := httptest.NewRequest("POST", "/api/manual-call", strings.NewReader(`{"name":"CRM test","phone":"+919999999999","mode":"web-sim"}`))
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "owner@example.com", OrgID: orgID, UserID: 9}))
		w := httptest.NewRecorder()
		s.manualCall(w, r)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var body struct {
			Stream string `json:"stream_sid"`
			Media  string `json:"media_stream_url"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		u, err := url.Parse(body.Media)
		require.NoError(t, err)
		claims, err := dial.VerifyWebSimTicket("secret", u.Query().Get("ticket"), body.Stream)
		require.NoError(t, err)
		require.Equal(t, orgID, claims.OrgID)
		info, ok := s.store.GetPendingCall(r.Context(), body.Stream)
		require.True(t, ok)
		require.Equal(t, orgID, info.OrgID)
		streams = append(streams, body.Stream)
	}
	require.NotEqual(t, streams[0], streams[1])
	for _, key := range []string{"latest", "phone:+919999999999"} {
		_, ok := s.store.GetPendingCall(context.Background(), key)
		require.False(t, ok, "API web-sim must not overwrite carrier fallback state")
	}
}

func TestAPIDemoRecordingUploadCannotWriteProductionTranscript(t *testing.T) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "demo.webm")
	require.NoError(t, err)
	_, err = file.Write([]byte("demo audio"))
	require.NoError(t, err)
	require.NoError(t, form.WriteField("stream_sid", "web_sim_api_isolated"))
	require.NoError(t, form.WriteField("lead_id", "999"))
	require.NoError(t, form.Close())
	s := &Server{cfg: &config.Config{RecordingsDir: t.TempDir(), SuperAdminEmail: "owner@example.com"}, logger: zap.NewNop()}
	r := httptest.NewRequest("POST", "/api/upload-recording", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "owner@example.com", OrgID: 7, UserID: 9}))
	w := httptest.NewRecorder()
	s.uploadRecording(w, r)
	require.Equal(t, 400, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "recorded server-side")
}

func TestManualWebSimNeedsNoLeadNameOrPhone(t *testing.T) {
	log := zap.NewNop()
	repository := &memoryWebSimStore{}
	s := &Server{cfg: &config.Config{JWTSecret: "secret", SuperAdminEmail: "owner@example.com"}, store: rstore.New("", log), logger: log, webSimSessions: repository}
	r := httptest.NewRequest("POST", "/api/manual-call", strings.NewReader(`{"mode":"web-sim","client_reference":"crm-session-12"}`))
	r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, AuthClaims{Email: "owner@example.com", OrgID: 7, UserID: 9}))
	w := httptest.NewRecorder()
	s.manualCall(w, r)
	require.Equal(t, 200, w.Code, w.Body.String())
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "crm-session-12", body["client_reference"])
	require.Contains(t, body["result_url"], body["stream_sid"])
	info, ok := s.store.GetPendingCall(r.Context(), body["stream_sid"].(string))
	require.True(t, ok)
	require.Zero(t, info.LeadID)
	require.Empty(t, info.Phone)
	repository.fail = true
	r.Body = io.NopCloser(strings.NewReader(`{"mode":"web-sim"}`))
	w = httptest.NewRecorder()
	s.manualCall(w, r)
	require.Equal(t, 503, w.Code)
}
