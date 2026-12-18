package wshandler

import (
	"net/url"
	"testing"

	"github.com/globussoft/callified-backend/internal/config"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestConfigureVoicePipelinePreservesSavedProviderAndVoice(t *testing.T) {
	for _, provider := range []string{"sarvam", "elevenlabs", "smallestai", "gemini_live", ""} {
		t.Run(provider, func(t *testing.T) {
			h := &Handler{cfg: &config.Config{}}
			sess := NewCallSession("saved-provider", nil, zap.NewNop())
			sess.TTSProvider, sess.TTSVoiceID = provider, "saved-voice"
			sess.GeminiLive = true
			h.configureVoicePipeline(sess)
			require.Equal(t, provider == "gemini_live", sess.GeminiLive)
			require.Equal(t, provider, sess.TTSProvider)
			require.Equal(t, "saved-voice", sess.TTSVoiceID)
		})
	}
}

func TestConfigureVoicePipelineAcceptsSeparateLiveGatewayKey(t *testing.T) {
	h := &Handler{cfg: &config.Config{GeminiLiveURL: "wss://example.com/live", GeminiLiveAPIKey: "gateway-key"}}
	sess := NewCallSession("web_sim_test", nil, zap.NewNop())
	sess.TTSProvider = "gemini_live"

	h.configureVoicePipeline(sess)
	require.True(t, sess.GeminiLive)
}

func TestValidateMediaStreamParamsAllowsGeminiLive(t *testing.T) {
	require.Empty(t, validateMediaStreamParams(url.Values{"tts_provider": {"gemini_live"}}))
}

func TestConfigureVoicePipelineKeepsBrowserBridgeOutOfGemini(t *testing.T) {
	for _, provider := range []string{"sarvam", "gemini_live", ""} {
		t.Run(provider, func(t *testing.T) {
			h := &Handler{cfg: &config.Config{}}
			sess := NewCallSession("bridge-test", nil, zap.NewNop())
			sess.IsBridge = true
			sess.GeminiLive = true // Clear stale AI state when bridge mode is known.
			sess.TTSProvider, sess.TTSVoiceID = provider, "original-voice"
			h.configureVoicePipeline(sess)
			require.False(t, sess.GeminiLive)
			require.Equal(t, provider, sess.TTSProvider)
			require.Equal(t, "original-voice", sess.TTSVoiceID)
		})
	}
}
