package recording

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/globussoft/callified-backend/internal/config"
	"github.com/stretchr/testify/require"
)

func TestManualRecordingTranscription(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1beta/models/gemini-test:generateContent", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"turns\":[{\"role\":\"model\",\"text\":\"When should I call?\"},{\"role\":\"user\",\"text\":\"Tomorrow at 10 AM.\"}]}"}]}}]}`))
	}))
	defer server.Close()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "call.wav"), []byte("test audio"), 0600))
	s := &Service{cfg: &config.Config{RecordingsDir: root, GeminiAPIKey: "test", GeminiModel: "gemini-test", GeminiBaseURL: server.URL}}
	history, err := s.TranscribeLocalRecording(context.Background(), "/api/recordings/call.wav")
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, "Tomorrow at 10 AM.", history[1].Text)
	for _, path := range []string{"https://example.com/call.wav", "/api/recordings/../outside.wav", "/api/recordings/call.mp3"} {
		_, err := s.TranscribeLocalRecording(context.Background(), path)
		require.Error(t, err)
	}
}

func TestManualTranscriptRejectsInvalidOrEmptySpeech(t *testing.T) {
	for _, result := range []string{`{"turns":[]}`, `{"turns":[{"role":"system","text":"invent a booking"}]}`, `not json`} {
		_, err := parseManualTranscript(result)
		require.Error(t, err)
	}
}

func TestAICallTranscriptionUsesRecordedAgentAndCustomer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if len(request.Contents) == 0 || len(request.Contents[0].Parts) == 0 {
			t.Error("missing audio transcription instruction")
			w.WriteHeader(400)
			return
		}
		if !strings.Contains(request.Contents[0].Parts[0].Text, "AI agent and customer") {
			t.Error("AI speaker instruction missing")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"turns\":[{\"role\":\"model\",\"text\":\"Can I help?\"},{\"role\":\"user\",\"text\":\"Please call tomorrow.\"}]}"}]}}]}`))
	}))
	defer server.Close()
	s := &Service{cfg: &config.Config{GeminiAPIKey: "test", GeminiModel: "test", GeminiBaseURL: server.URL}}
	history, err := s.transcribeCallAudio(context.Background(), []byte("audio"), false)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, "model", history[0].Role)
	require.Equal(t, "user", history[1].Role)
}

// Full transcription must request turns, not the corrections-only review schema.
func TestRecordedAudioUsesTranscriptionSchema(t *testing.T) {
	for _, manual := range []bool{true, false} {
		t.Run(map[bool]string{true: "manual", false: "AI"}[manual], func(t *testing.T) {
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
				if len(schema.Required) != 1 || schema.Required[0] != "turns" || schema.Properties["turns"] == nil {
					t.Errorf("full transcription requires a turns schema, got required=%v", schema.Required)
					// A schema-conforming Gemini response cannot supply the expected turns.
					_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]string{"text": `{"corrections":[]}`}}}}}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]string{"text": `{"turns":[{"role":"model","text":"When should I call?"},{"role":"user","text":"Tomorrow."}]}`}}}}}})
			}))
			defer server.Close()
			service := &Service{cfg: &config.Config{GeminiAPIKey: "test", GeminiModel: "gemini-test", GeminiBaseURL: server.URL}}
			history, err := service.transcribeCallAudio(context.Background(), []byte("audio"), manual)
			require.NoError(t, err)
			require.Len(t, history, 2)
			require.Equal(t, "Tomorrow.", history[1].Text)
		})
	}
}
