package realtime

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	conversationprompt "github.com/globussoft/callified-backend/internal/prompt"
	"github.com/stretchr/testify/assert"
)

func TestLiveSetupRetainsManualNoteFollowUpsAndQuestionLimits(t *testing.T) {
	flow := "Ask only these questions: quantity and location. No additional questions."
	notes := "Reference notes:\nAluminium windows are available with sound-insulating glass."
	client := New(Config{
		Model: "test", Voice: "Kore", Language: "en",
		SystemPrompt: flow + "\n" + notes + conversationprompt.ConversationGuidance,
	}, Callbacks{})
	setup := client.setupMessage()["setup"].(map[string]any)
	parts := setup["systemInstruction"].(map[string]any)["parts"].([]map[string]string)
	got := parts[0]["text"]
	assert.Contains(t, got, flow)
	assert.Contains(t, got, notes)
	assert.Equal(t, 1, strings.Count(got, "MANUAL-NOTE FOLLOW-UPS"))
	assert.Contains(t, got, "QUESTION RESTRICTIONS")
	assert.Contains(t, got, "take precedence over permission to generate follow-ups")
}

func TestSetupEnablesNativeLiveAudioFeatures(t *testing.T) {
	client := New(Config{
		Model: "gemini-3.8-live", Voice: "Kore", Language: "te",
		SystemPrompt: "Product: Globus CRM",
	}, Callbacks{})
	raw, err := json.Marshal(client.setupMessage())
	assert.NoError(t, err)
	setup := string(raw)

	assert.Contains(t, setup, `"responseModalities":["AUDIO"]`)
	assert.Contains(t, setup, `"voiceName":"Kore"`)
	assert.Contains(t, setup, `"inputAudioTranscription":{}`)
	assert.Contains(t, setup, `"outputAudioTranscription":{}`)
	assert.Contains(t, setup, `"activityHandling":"START_OF_ACTIVITY_INTERRUPTS"`)
	assert.Contains(t, setup, `"startOfSpeechSensitivity":"START_SENSITIVITY_HIGH"`)
	assert.Contains(t, setup, `"turnCoverage":"TURN_INCLUDES_ONLY_ACTIVITY"`)
	assert.Contains(t, setup, `"silenceDurationMs":600`)
	assert.Contains(t, setup, `"contextWindowCompression":{"slidingWindow":{}}`)
	assert.Contains(t, setup, `"sessionResumption":{}`)
	assert.Contains(t, setup, `"complete_call"`)
	assert.Contains(t, setup, `"conversation_completed"`)
	assert.Contains(t, setup, `"search_product_knowledge"`)
	assert.Contains(t, setup, `"switch_language"`)
	assert.Contains(t, setup, `"language_code"`)
	assert.Contains(t, setup, `"appointment_date"`)
	assert.Contains(t, setup, `"appointment_time"`)
	assert.Contains(t, setup, "Product: Globus CRM")
}

func TestBuildLiveSystemPromptRemovesLegacyHangupInstructions(t *testing.T) {
	prompt := `You are a helpful sales agent.
End the final reply with [HANGUP].
Keep answers short.
Example: Thank you. [hangup]`

	got := buildLiveSystemPrompt(prompt, "te")

	assert.NotContains(t, strings.ToUpper(got), "[HANGUP]")
	assert.Contains(t, got, "You are a helpful sales agent.")
	assert.Contains(t, got, "Keep answers short.")
	assert.Contains(t, got, "call complete_call")
	assert.Contains(t, got, "do not automatically repeat the previous question")
	assert.Contains(t, got, "## ADAPTIVE CONVERSATION POLICY")
	assert.Contains(t, got, "Do not volunteer technical implementation details")
	assert.Contains(t, got, "Collect both a customer-provided day/date and an exact clock time")
	assert.Contains(t, got, "ask only for the missing detail")
	assert.Contains(t, got, "Do not force an extra confirmation")
	assert.Contains(t, got, "Having a date and time does not by itself mean the conversation is finished")
}

func TestBuildLiveSystemPromptMakesGeminiSpeakLegacyTTSGreeting(t *testing.T) {
	prompt := `## CALL FLOW
1. Intro (already spoken by TTS): acknowledge it naturally, then confirm the key details from PREVIOUS CALLS in ONE question.`

	got := buildLiveSystemPrompt(prompt, "en")

	assert.NotContains(t, got, "already spoken by TTS")
	assert.Contains(t, got, "Opening: speak the clientContent greeting once in CURRENT_REPLY_LANGUAGE, then confirm")
	assert.Contains(t, got, "There is no separate TTS greeting in a Gemini Live call")
	assert.Contains(t, got, "translate it naturally into CURRENT_REPLY_LANGUAGE")
	assert.NotContains(t, got, "verbatim")
}

func TestLiveConversationPolicyRetainsLongInterviewMaterial(t *testing.T) {
	// This checks prompt transport and conflicting controls, not model quality.
	reference := strings.Repeat("Reference: Go payment retries and idempotency.\n", 1500) + "FINAL_PAGE_REQUIREMENT"
	base := "Interview the candidate's backend experience.\n" + reference
	first := buildLiveSystemPrompt(base, "en")
	second := buildLiveSystemPrompt(first, "en")
	for _, got := range []string{first, second} {
		assert.Contains(t, got, reference)
		assert.Equal(t, 1, strings.Count(got, "## ADAPTIVE CONVERSATION POLICY"))
		assert.NotContains(t, got, "Do not advance until the customer clearly answers the current step")
		assert.NotContains(t, got, "same unanswered CALL FLOW step")
		assert.Contains(t, got, "ask a relevant follow-up such as how they handled retries")
	}
}

func TestRequestResponseUsesBoundedLiveControlQueue(t *testing.T) {
	client := New(Config{}, Callbacks{})
	assert.True(t, client.RequestResponse("close the call"))
	assert.False(t, client.RequestResponse("   "))
}

func TestRejectedAppointmentToolResponseRequiresValidFutureSlot(t *testing.T) {
	got := rejectedCompleteCallResult("appointment_booked")
	assert.Contains(t, got, "missing, invalid, or not in the future")
	assert.Contains(t, got, "Follow the configured call flow")
	assert.Contains(t, got, "ask only for the missing or invalid calendar detail")
	assert.Contains(t, got, "do not say goodbye")
}

func TestGeminiLiveDirectGoogleConnectionSettings(t *testing.T) {
	const googleLiveURL = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	client := New(Config{URL: googleLiveURL, APIKey: "google-key", AuthMode: "google_api_key"}, Callbacks{})
	endpoint, header, err := client.connectionSettings()
	assert.NoError(t, err)
	assert.Equal(t, googleLiveURL, endpoint)
	assert.Equal(t, "google-key", header.Get("x-goog-api-key"))
	assert.Empty(t, header.Get("Authorization"))
}

func TestGeminiLiveCentralGatewayConnectionSettings(t *testing.T) {
	client := New(Config{
		URL:      "wss://centralized-gemini.globussoft.com/nx/direct/",
		APIKey:   "gateway-key",
		AuthMode: "bearer",
	}, Callbacks{})
	endpoint, header, err := client.connectionSettings()
	assert.NoError(t, err)
	assert.Equal(t, "wss://centralized-gemini.globussoft.com/nx/direct/", endpoint)
	assert.Equal(t, "Bearer gateway-key", header.Get("Authorization"))
	assert.Empty(t, header.Get("x-goog-api-key"))
}

func TestGeminiLiveRejectsInvalidConnectionConfiguration(t *testing.T) {
	tests := []Config{
		{APIKey: "key", AuthMode: "bearer"},
		{URL: "https://example.com/live", APIKey: "key", AuthMode: "bearer"},
		{URL: "ws://example.com/live", APIKey: "key", AuthMode: "bearer"},
		{URL: "wss://example.com/live", APIKey: "key", AuthMode: "unknown"},
		{URL: "wss://example.com/live", AuthMode: "bearer"},
	}
	for _, cfg := range tests {
		_, _, err := New(cfg, Callbacks{}).connectionSettings()
		assert.Error(t, err)
	}
}

func TestLiveControlMessageInterruptsGeneration(t *testing.T) {
	message := liveControlMessage("RESPOND IN TELUGU")
	clientContent := message["clientContent"].(map[string]any)
	assert.Equal(t, true, clientContent["turnComplete"])
	turns := clientContent["turns"].([]any)
	turn := turns[0].(map[string]any)
	parts := turn["parts"].([]any)
	assert.Equal(t, "RESPOND IN TELUGU", parts[0].(map[string]string)["text"])
}

func TestRealtimeAudioMessagePreservesEightKHzPCM(t *testing.T) {
	pcm8k := []byte{0x01, 0x02, 0x7f, 0x80, 0xfe, 0xff}
	msg := realtimeAudioMessage(pcm8k)
	realtimeInput := msg["realtimeInput"].(map[string]any)
	audioPart := realtimeInput["audio"].(map[string]string)

	assert.Equal(t, "audio/pcm;rate=8000", audioPart["mimeType"])
	decoded, err := base64.StdEncoding.DecodeString(audioPart["data"])
	assert.NoError(t, err)
	assert.Equal(t, pcm8k, decoded)
}

func TestBuildLiveSystemPromptAddsCampaignLanguageGuidance(t *testing.T) {
	got := buildLiveSystemPrompt(`[LANG:te]
Be helpful.
Respond only in Telugu.
## LANGUAGE
- Banned formal/written register: example
- English words (e.g. meeting) mix in naturally.
ONLY switch language if the customer explicitly asks.
If they use another language, do NOT switch. Keep replying in the configured language.`, "te")

	assert.Contains(t, got, "Telugu (te)")
	assert.Contains(t, got, "CURRENT_REPLY_LANGUAGE is locked")
	assert.Contains(t, got, "explicitly requests another supported language")
	assert.Contains(t, got, "call switch_language")
	assert.Contains(t, got, "Change CURRENT_REPLY_LANGUAGE only when the tool result is accepted")
	assert.Contains(t, got, "CURRENT_REPLY_LANGUAGE")
	assert.Contains(t, got, "Native script, Romanized speech")
	assert.Contains(t, got, "switch only after an explicit confirmation")
	assert.NotContains(t, got, "ENGLISH VOICE AND ACCENT")
	assert.NotContains(t, got, "Indian English accent")
	assert.NotContains(t, got, "Respond only in Telugu")
	assert.NotContains(t, got, "Change it only after either")
	assert.NotContains(t, got, "strong language evidence")
	assert.NotContains(t, got, "[LANG:te]")
	assert.NotContains(t, got, "## LANGUAGE")
	assert.NotContains(t, got, "Banned formal/written register")
	assert.NotContains(t, got, "English words (e.g.")
	assert.True(t, strings.HasSuffix(got, "Never announce or discuss a language switch."), "language policy must remain the final instruction")
}

func TestBuildLiveSystemPromptIgnoresUnknownLanguage(t *testing.T) {
	got := buildLiveSystemPrompt("Be helpful.", "unknown")

	assert.NotContains(t, got, "LIVE AUDIO LANGUAGE")
}

func TestReplyLanguageTracksApprovedSwitches(t *testing.T) {
	language := "kn"
	client := New(Config{Language: "kn"}, Callbacks{CurrentReplyLanguage: func() string { return language }})
	assert.Contains(t, client.withReplyLanguage("Recover naturally"), "CURRENT_REPLY_LANGUAGE=kn")
	// The guard changes only after accepting an explicit customer request.
	language = "hi"
	got := client.withReplyLanguage("Recover naturally")
	assert.Contains(t, got, "CURRENT_REPLY_LANGUAGE=hi")
	assert.NotContains(t, got, "CURRENT_REPLY_LANGUAGE=kn")
	assert.Contains(t, got, "Recover naturally")
	assert.Contains(t, got, "Never speak this reminder")
}

func TestReplyLanguageFallsBackBeforePrewarmAttachment(t *testing.T) {
	client := New(Config{Language: "kn"}, Callbacks{CurrentReplyLanguage: func() string { return "" }})
	assert.Contains(t, client.replyLanguageInstruction(), "CURRENT_REPLY_LANGUAGE=kn")
	assert.Equal(t, "recover", New(Config{}, Callbacks{}).withReplyLanguage("recover"))
}

func TestCustomGreetingUsesCampaignLanguage(t *testing.T) {
	greeting := "नमस्ते, मैं GlobusCRM से बोल रही हूँ। क्या आपके पास 15 मिनट हैं?"
	client := New(Config{Language: "kn", Greeting: greeting}, Callbacks{})
	got := client.greetingInstruction()
	assert.Contains(t, got, greeting)
	assert.Contains(t, got, "CURRENT_REPLY_LANGUAGE=kn")
	assert.Contains(t, got, "Translate naturally if needed")
	assert.Contains(t, got, "preserve its meaning, names, company names, product names, numbers, and facts")
	assert.Contains(t, got, "If already in CURRENT_REPLY_LANGUAGE, keep its wording")
	assert.NotContains(t, got, "verbatim")
	assert.NotContains(t, buildLiveSystemPrompt("", "kn"), "exact clientContent greeting")
}

func TestLiveProductOpeningAllowsTranslation(t *testing.T) {
	prompt := "## PRODUCT OPENING\nThe supplied opening greeting is the complete first call-flow step. Speak every sentence verbatim in one opening turn. Questions inside it are rhetorical until the opening is complete. Do not prepend an introduction, shorten, translate, or repeat it. If the customer interrupts, address their response naturally."
	got := buildLiveSystemPrompt(prompt, "kn")
	assert.NotContains(t, got, "verbatim")
	assert.NotContains(t, got, "shorten, translate")
	assert.Contains(t, got, "Questions inside it are rhetorical until the opening is complete")
	assert.Contains(t, got, "If the customer interrupts, address their response naturally")
	assert.Contains(t, got, "translating naturally if needed")
}

func TestLiveKeepsProductFollowUpOffDespiteGenericGuidance(t *testing.T) {
	setting := "## PRODUCT FOLLOW-UP SETTING\nOFF: Ask only questions specified in the configured call flow."
	got := buildLiveSystemPrompt("Call flow: ask quantity and location.\n"+setting+conversationprompt.ConversationGuidance, "en")
	assert.Contains(t, got, setting)
	assert.Contains(t, got, "When that setting is OFF, its restriction overrides")
	assert.Equal(t, 1, strings.Count(got, "## ADAPTIVE CONVERSATION POLICY"))
}

func TestEnglishCustomGreetingUsesHindiCampaignLanguage(t *testing.T) {
	const greeting = "Hello, this is Priya from Callified. May I take 15 minutes?"
	client := New(Config{Language: "hi", Greeting: greeting}, Callbacks{})
	instruction := client.greetingInstruction()
	assert.Contains(t, instruction, greeting, "keep the customer's configured content")
	assert.Contains(t, instruction, "CURRENT_REPLY_LANGUAGE=hi")
	assert.Contains(t, instruction, "Translate naturally if needed")
	assert.Contains(t, instruction, "preserve its meaning, names, company names, product names, numbers, and facts")
	assert.NotContains(t, instruction, "exact greeting")
	assert.NotContains(t, instruction, "verbatim")
	assert.Contains(t, buildLiveSystemPrompt("", "hi"), "opening greeting must also use CURRENT_REPLY_LANGUAGE")
}
