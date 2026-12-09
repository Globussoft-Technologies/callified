package recording

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/globussoft/callified-backend/internal/audio"
	"github.com/globussoft/callified-backend/internal/config"
	"github.com/globussoft/callified-backend/internal/llm"
	"github.com/stretchr/testify/require"
)

func TestCustomerAudioCorrectionPreservesOriginalAndAgent(t *testing.T) {
	history := []llm.ChatMessage{{Role: "model", Text: "Where?"}, {Role: "user", Text: "code mongla"}, {Role: "model", Text: "Thanks."}}
	verified, suggestions, err := applyTranscriptCorrections(history, []int{1}, `{"corrections":[{"index":0,"corrected":"Koramangala","confidence":"high"}]}`)
	if err != nil || verified[1].Text != "code mongla" || suggestions[1] != "Koramangala" || verified[0].Text != "Where?" || history[1].Text != "code mongla" {
		t.Fatalf("unexpected correction: history=%v suggestions=%v err=%v", verified, suggestions, err)
	}
	encoded, _ := historyToTranscriptWithSuggestions(verified, suggestions)
	var turns []map[string]string
	if err := json.Unmarshal([]byte(encoded), &turns); err != nil || turns[1]["suggested_text"] != "Koramangala" || turns[1]["text"] != "code mongla" {
		t.Fatalf("persisted transcript lost audit text: %s err=%v", encoded, err)
	}
}

func TestCustomerAudioSuggestionsCannotRewriteAutomatedDecisions(t *testing.T) {
	for _, tc := range []struct{ original, corrected string }{
		{"I do not want an appointment", "I want an appointment"},
		{"Tomorrow at ten in the morning", "Tomorrow at eleven in the morning"},
		{"नहीं", "हाँ"},
	} {
		history := []llm.ChatMessage{{Role: "user", Text: tc.original}}
		response, _ := json.Marshal(transcriptCorrectionResponse{Corrections: []transcriptCorrection{{Index: 0, Corrected: tc.corrected, Confidence: "high"}}})
		canonical, suggestions, err := applyTranscriptCorrections(history, []int{0}, string(response))
		if err != nil || canonical[0].Text != tc.original || history[0].Text != tc.original {
			t.Fatalf("automated analysis history was rewritten: %v, err=%v", canonical, err)
		}
		encoded, _ := historyToTranscriptWithSuggestions(canonical, suggestions)
		var turns []map[string]string
		if err := json.Unmarshal([]byte(encoded), &turns); err != nil || turns[0]["text"] != tc.original || turns[0]["suggested_text"] != tc.corrected {
			t.Fatalf("canonical text or review suggestion lost: %s, err=%v", encoded, err)
		}
	}
}

func TestCustomerAudioCorrectionRejectsRiskyChanges(t *testing.T) {
	for _, tc := range []struct{ original, corrected string }{
		{"10 AM", "11 AM"}, {"Yes", "No"}, {"Koramangala", "A completely different long made-up appointment sentence"},
	} {
		if safeTranscriptCorrection(tc.original, tc.corrected) {
			t.Errorf("accepted risky correction %q -> %q", tc.original, tc.corrected)
		}
	}
}

func TestCustomerMonoWAVExcludesAgentChannel(t *testing.T) {
	stereo := audio.BuildStereoWAV([]audio.TimedChunk{{Data: []byte{1, 0, 2, 0}}}, nil)
	mono, err := audio.CustomerMonoWAV(stereo)
	if err != nil || len(mono) == 0 {
		t.Fatalf("customer channel extraction failed: %v", err)
	}
	if _, err := audio.CustomerMonoWAV([]byte("bad")); err == nil {
		t.Fatal("malformed WAV accepted")
	}
}

func TestAudioReviewMalformedResponseRetainsOriginal(t *testing.T) {
	history := []llm.ChatMessage{{Role: "user", Text: "Original customer words"}}
	for _, raw := range []string{"", `{"corrections":[`, `{}`, `{"corrections":null}`, `{"corrections":{}}`} {
		original, suggestions, err := applyTranscriptCorrections(history, []int{0}, raw)
		if err == nil || len(suggestions) != 0 || original[0].Text != history[0].Text {
			t.Fatalf("unsafe response handling for %q: %v %v", raw, suggestions, err)
		}
	}
	original, suggestions, err := applyTranscriptCorrections(history, []int{0}, `{"corrections":[]}`)
	if err != nil || len(suggestions) != 0 || original[0].Text != history[0].Text {
		t.Fatal("valid empty review rejected")
	}
}

func TestTranscriptReviewBudgetScalesAndIsBounded(t *testing.T) {
	for _, tc := range []struct{ segments, want int }{{0, 2048}, {8, 2048}, {9, 2304}, {20, 5120}, {32, 8192}, {1000, 8192}} {
		if got := transcriptReviewTokenBudget(tc.segments); got != tc.want {
			t.Fatalf("segments=%d: got %d, want %d", tc.segments, got, tc.want)
		}
	}
}

func TestCustomerAudioReviewUsesCorrectionSchema(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			GenerationConfig struct {
				Schema struct {
					Required   []string                   `json:"required"`
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"responseSchema"`
			} `json:"generationConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		schema := request.GenerationConfig.Schema
		if len(schema.Required) != 1 || schema.Required[0] != "corrections" || schema.Properties["corrections"] == nil || schema.Properties["turns"] != nil {
			t.Errorf("customer review requires a corrections-only schema, got %v", schema.Required)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]string{"text": `{"corrections":[{"index":0,"corrected":"Koramangala","confidence":"high"}]}`}}}}}})
	}))
	defer server.Close()
	service := &Service{cfg: &config.Config{GeminiAPIKey: "test", GeminiModel: "gemini-test", GeminiBaseURL: server.URL}}
	history := []llm.ChatMessage{{Role: "user", Text: "code mongla"}}
	stereo := audio.BuildStereoWAV([]audio.TimedChunk{{Data: []byte{1, 0, 2, 0}}}, nil)
	original, suggestions, err := service.verifyCustomerTranscript(context.Background(), history, stereo)
	require.NoError(t, err)
	require.Equal(t, "code mongla", original[0].Text)
	require.Equal(t, "Koramangala", suggestions[0])
}
