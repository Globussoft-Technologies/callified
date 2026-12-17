package recording

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/globussoft/callified-backend/internal/config"
	"github.com/globussoft/callified-backend/internal/db"
	"github.com/globussoft/callified-backend/internal/llm"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestDemoDetailedReportPreservesAnalysisAndDialDefaults(t *testing.T) {
	summary := strings.Repeat("The customer asked about CRM integration and requested further information. ", 6)
	var prompts []string
	var limits []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			System struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"system_instruction"`
			Generation struct {
				Max int `json:"maxOutputTokens"`
			} `json:"generationConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if len(request.System.Parts) == 0 {
			t.Error("missing analysis prompt")
			w.WriteHeader(400)
			return
		}
		prompts = append(prompts, request.System.Parts[0].Text)
		limits = append(limits, request.Generation.Max)
		analysisJSON, _ := json.Marshal(analysis{QualityScore: 3, Sentiment: "neutral", CallOutcome: "pending", Summary: summary, WhatWentWell: "Answered integration questions", WhatWentWrong: "No follow-up time confirmed", Insights: "Confirm the next action", PromptImprovementSuggestion: "Ask for a specific follow-up time", DispositionCode: "follow_up"})
		event, _ := json.Marshal(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]string{"text": string(analysisJSON)}}}}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", event)
	}))
	defer server.Close()
	cfg := &config.Config{GeminiAPIKey: "test", GeminiModel: "test", GeminiBaseURL: server.URL}
	store := &isolatedDemoStore{}
	s := &Service{demoStore: store, cfg: cfg, llm: llm.NewProvider(cfg, zap.NewNop()), log: zap.NewNop()}
	history := []llm.ChatMessage{{Role: "model", Text: "What would you like to know?"}, {Role: "user", Text: "Tell me about CRM integration."}}
	s.SaveAndAnalyze(context.Background(), SaveRequest{StreamSid: "web_sim_api_report", OrgID: 7, CampaignID: 11, UserID: 9, TTSLanguage: "en", ChatHistory: history})
	require.Equal(t, summary, store.result.Summary)
	require.Greater(t, len(store.result.Summary), 240)
	require.Equal(t, "completed", store.result.AnalysisStatus)
	require.Equal(t, "Confirm the next action", store.result.Conclusion.Insights)
	require.Equal(t, "Ask for a specific follow-up time", store.result.Conclusion.PromptImprovementSuggestion)
	require.Zero(t, store.transcript.LeadID)
	_, err := s.analyzeCall(context.Background(), history, db.DefaultDispositionOptions())
	require.NoError(t, err)
	require.Len(t, prompts, 2)
	require.Contains(t, prompts[0], "DEMO REPORT SUMMARY OVERRIDE")
	require.Equal(t, analysisSystemPrompt, prompts[1], "normal dial analysis must retain its original prompt")
	require.Equal(t, []int{2400, 1500}, limits)
}
