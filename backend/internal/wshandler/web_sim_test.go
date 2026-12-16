package wshandler

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/globussoft/callified-backend/internal/dial"
	rstore "github.com/globussoft/callified-backend/internal/redis"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestWebSimConsumesOnlyItsOwnSession(t *testing.T) {
	h := newTestHandler(t)
	h.cfg.JWTSecret = "secret"
	for _, tc := range []struct {
		stream string
		org    int64
	}{{"web_sim_api_a", 7}, {"web_sim_api_b", 8}} {
		require.NoError(t, h.store.SetPendingCall(context.Background(), tc.stream, rstore.PendingCallInfo{OrgID: tc.org, UserID: 9, CampaignID: tc.org + 10, Phone: "+919999999999", TTSLanguage: "hi"}))
	}
	ticket, err := dial.WebSimTicket("secret", "web_sim_api_a", 7, 9)
	require.NoError(t, err)
	r := httptest.NewRequest("GET", "/media-stream", nil)
	q := url.Values{"stream_sid": {"web_sim_api_b"}, "ticket": {ticket}}
	_, err = h.consumeWebSimSession(r, q)
	require.Error(t, err)
	q.Set("stream_sid", "web_sim_api_a")
	info, err := h.consumeWebSimSession(r, q)
	require.NoError(t, err)
	require.EqualValues(t, 7, info.OrgID)
	_, err = h.consumeWebSimSession(r, q)
	require.Error(t, err, "a media ticket must be one-use")
	_, ok := h.store.GetPendingCall(r.Context(), "web_sim_api_b")
	require.True(t, ok, "another tenant's session must remain untouched")
}

func TestWebSimUpgradeLoadsTrustedContextBeforeStart(t *testing.T) {
	h := newTestHandler(t)
	h.cfg.JWTSecret = "secret"
	const stream = "web_sim_api_upgrade"
	require.NoError(t, h.store.SetPendingCall(context.Background(), stream, rstore.PendingCallInfo{
		OrgID: 7, UserID: 9, UserEmail: "owner@example.com", CampaignID: 11, TTSLanguage: "hi",
	}))
	ticket, err := dial.WebSimTicket("secret", stream, 7, 9)
	require.NoError(t, err)
	srv := httptest.NewServer(h)
	defer srv.Close()
	query := url.Values{"stream_sid": {stream}, "mode": {"web-sim"}, "ticket": {ticket},
		"org_id": {"999"}, "campaign_id": {"888"}, "tts_language": {"en"}, "voice": {"forged"}}
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/media-stream?" + query.Encode()
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	resp.Body.Close()
	defer conn.Close()
	var sess *CallSession
	require.Eventually(t, func() bool {
		v, ok := h.sessions.Load(stream)
		if ok {
			sess = v.(*CallSession)
		}
		return ok
	}, time.Second, time.Millisecond)
	require.True(t, sess.VerifiedWebSim)
	require.EqualValues(t, 7, sess.OrgID)
	require.EqualValues(t, 11, sess.CampaignID)
	require.Equal(t, "hi", sess.Language)
	_, replay, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.Error(t, err)
	require.Equal(t, 401, replay.StatusCode)
	replay.Body.Close()
	sendStop(conn)
}

func TestWebSimStartPreservesIdentityAndStartsAudio(t *testing.T) {
	h := newTestHandler(t)
	sess := NewCallSession("web_sim_api_test", nil, h.log)
	applyWebSimContext(sess, rstore.PendingCallInfo{OrgID: 7, UserID: 9, UserEmail: "owner@example.com", CampaignID: 11, TTSProvider: "gemini_live", TTSVoiceID: "Aoede", TTSLanguage: "hi"})
	started, greeted := false, false
	sess.StartSTT = func() { started = true }
	sess.SendGreeting = func() { greeted = true }
	h.handleStartEvent(context.Background(), sess, map[string]interface{}{"start": map[string]interface{}{
		"streamSid": "forged", "call_sid": "carrier", "user_email": "other@example.com", "org_id": float64(999),
	}})
	require.True(t, started)
	require.True(t, greeted)
	require.Equal(t, "web_sim_api_test", sess.StreamSid)
	require.Empty(t, sess.CallSid)
	require.EqualValues(t, 7, sess.OrgID)
	require.EqualValues(t, 11, sess.CampaignID)
	require.EqualValues(t, 9, sess.UserID)
	require.Equal(t, "owner@example.com", sess.UserEmail)
	require.Equal(t, "hi", sess.Language)
	require.Equal(t, "gemini_live", sess.TTSProvider)
	require.False(t, sess.UseUlaw)
	require.True(t, sess.SkipCredits)
}

func TestWebSimCannotBypassTicketByRemovingMode(t *testing.T) {
	h := newTestHandler(t)
	h.cfg.JWTSecret = "secret"
	for _, query := range []string{"mode=web-sim", "stream_sid=web_sim_api_test", "mode=web-sim&stream_sid=web_sim_api_test&ticket=invalid"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/media-stream?"+query, nil))
		require.Equal(t, 401, w.Code)
	}
}

func TestAPIDemoCannotAttachARealLeadForDisplay(t *testing.T) {
	h := newTestHandler(t)
	sess := NewCallSession("web_sim_api_no_lead", nil, h.log)
	applyWebSimContext(sess, rstore.PendingCallInfo{LeadID: 999, Phone: "+919999999999", OrgID: 7, UserID: 9})
	require.Zero(t, sess.LeadID)
	_, phone := h.leadLabel(context.Background(), sess) // A real-lead lookup would panic with the nil DB.
	require.Equal(t, "+919999999999", phone)
	require.Zero(t, sess.LeadID)
}

func TestAPIDemosAreExcludedFromProductionActiveCalls(t *testing.T) {
	h := newTestHandler(t)
	demo := NewCallSession("web_sim_api_demo", nil, h.log)
	demo.VerifiedWebSim = true
	live := NewCallSession("exotel-live", nil, h.log)
	h.sessions.Store(demo.StreamSid, demo)
	h.sessions.Store(live.StreamSid, live)
	calls := h.ActiveSessions()
	require.Len(t, calls, 1)
	require.Equal(t, live.StreamSid, calls[0].StreamSid)
}

func TestAPIDemoDoesNotPublishProductionCampaignEvents(t *testing.T) {
	redis := miniredis.RunT(t)
	h := newTestHandler(t)
	h.cfg.JWTSecret = "secret"
	h.store = rstore.New("redis://"+redis.Addr(), h.log)
	const sid = "web_sim_api_no_campaign_events"
	require.NoError(t, h.store.SetPendingCall(context.Background(), sid, rstore.PendingCallInfo{OrgID: 7, CampaignID: 11, UserID: 9}))
	ticket, err := dial.WebSimTicket("secret", sid, 7, 9)
	require.NoError(t, err)
	srv := httptest.NewServer(h)
	defer srv.Close()
	conn := dialWS(t, srv.URL+"?"+url.Values{"stream_sid": {sid}, "mode": {"web-sim"}, "ticket": {ticket}}.Encode())
	defer conn.Close()
	sendStop(conn)
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	_, _, err = conn.ReadMessage()
	require.Error(t, err)
	require.False(t, redis.Exists("callified:campaign:history:11"))
	require.False(t, redis.Exists("callified:campaign:history:all"))
}
