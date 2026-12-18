package recording

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/globussoft/callified-backend/internal/config"
	"github.com/globussoft/callified-backend/internal/db"
	"github.com/globussoft/callified-backend/internal/llm"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestWebSimResultUsesFinalTranscriptAndExactSession(t *testing.T) {
	req := SaveRequest{StreamSid: "web_sim_api_a", CampaignID: 11, OrgID: 7, UserID: 9, ClientReference: "crm-12", DurationS: 42}
	transcript := &db.Transcript{ID: 17, TTSLanguage: "en", Transcript: json.RawMessage(`[{"role":"User","text":"Corrected final speech"}]`), RecordingURL: "/api/recordings/test.wav"}
	review := &db.CallReview{TranscriptID: 17, QualityScore: 3, WhatWentWell: "Answered the question", WhatWentWrong: "No next step", Summary: "Customer requested details", CallOutcome: "pending", Sentiment: "neutral"}
	result := webSimResult(req, transcript, review, true, 1, "follow_up")
	data, err := json.Marshal(result)
	require.NoError(t, err)
	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &payload))
	require.IsType(t, []interface{}{}, payload["transcript"], "transcript must be an array, not JSON encoded as a string")
	require.Equal(t, req.StreamSid, payload["stream_sid"])
	require.Equal(t, req.ClientReference, payload["client_reference"])
	require.Equal(t, review.Summary, result.Summary)
	require.Equal(t, transcript.RecordingURL, result.RecordingURL)
	require.True(t, result.Ready)
	require.True(t, result.RecordingAvailable)
	require.Equal(t, "completed", result.AnalysisStatus)
	require.Equal(t, "en", result.Language)
	require.EqualValues(t, 3, *result.Score)
	require.Equal(t, "follow_up", result.LeadVerdict)
	require.Equal(t, review.WhatWentWell, result.WhatWentWell)
	require.Equal(t, review.WhatWentWrong, result.WhatWentWrong)
	require.True(t, result.IsDemo)
	require.Equal(t, "web_sim", result.TranscriptSource)
	noSpeech := webSimResult(req, transcript, review, false, 0, "no_answer")
	require.Equal(t, "no_speech", noSpeech.AnalysisStatus)
	require.Nil(t, noSpeech.Conclusion)
	failed := webSimResult(req, transcript, review, false, 1, "")
	require.Equal(t, "failed", failed.AnalysisStatus)
	require.Empty(t, failed.Summary, "do not fabricate a summary when analysis failed")
	require.Nil(t, failed.Score)
}

type isolatedDemoStore struct {
	transcript db.Transcript
	result     db.WebSimResult
	statuses   []string
}

func (d *isolatedDemoStore) GetCampaignByID(int64) (*db.Campaign, error) {
	return &db.Campaign{Name: "Demo"}, nil
}
func (d *isolatedDemoStore) SaveWebSimTranscript(_ context.Context, t db.Transcript) (int64, error) {
	t.ID = 17
	d.transcript = t
	return t.ID, nil
}
func (d *isolatedDemoStore) GetWebSimTranscript(context.Context, int64, string) (*db.Transcript, error) {
	return &d.transcript, nil
}
func (d *isolatedDemoStore) SetWebSimSessionStatus(_ context.Context, _ int64, _ string, status, _ string) error {
	d.statuses = append(d.statuses, status)
	return nil
}
func (d *isolatedDemoStore) CompleteWebSimSession(_ context.Context, _ int64, result db.WebSimResult) error {
	d.result = result
	return nil
}

func TestAPIDemoNeverCallsProductionDatabaseWriters(t *testing.T) {
	store := &isolatedDemoStore{}
	// A nil production DB makes any accidental lead/review/billing/activity write
	// fail immediately. The demo store exposes only isolated demo persistence.
	s := &Service{demoStore: store, cfg: &config.Config{}, log: zap.NewNop()}
	s.SaveAndAnalyze(context.Background(), SaveRequest{StreamSid: "web_sim_api_isolated", OrgID: 7, CampaignID: 11, UserID: 9,
		LeadID: 999, LeadPhone: "+919999999999", IsInbound: true, TTSLanguage: "en", ChatHistory: []llm.ChatMessage{{Role: "model", Text: "Hello"}}, DurationS: 3})
	require.Zero(t, store.transcript.LeadID)
	require.EqualValues(t, 11, store.transcript.CampaignID)
	require.Equal(t, []string{"processing"}, store.statuses)
	require.True(t, store.result.Ready)
	require.True(t, store.result.IsDemo)
	require.Equal(t, "no_answer", store.result.LeadVerdict)
	require.Equal(t, "no_speech", store.result.AnalysisStatus)
}
