// Package recording handles end-of-call processing: WAV saving, Gemini analysis,
// call review insertion, DND auto-add, and webhook + WA confirmation dispatch.
// This replaces the gRPC FinalizeCall Python call (Phase 4).
package recording

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/globussoft/callified-backend/internal/config"
	"github.com/globussoft/callified-backend/internal/db"
	"github.com/globussoft/callified-backend/internal/llm"
	"github.com/globussoft/callified-backend/internal/wa"
	"github.com/globussoft/callified-backend/internal/webhook"
)

// SaveRequest contains all data needed to save and analyze one call.
type SaveRequest struct {
	ClientReference string
	StreamSid       string
	CallSid         string
	LeadID          int64
	CampaignID      int64
	OrgID           int64
	UserID          int64
	LeadPhone       string
	AgentName       string
	TTSLanguage     string // language the call was synthesised in (hi/mr/bn/gu/pa/ta/te/kn/ml/en)
	ChatHistory     []llm.ChatMessage
	DurationS       float32
	StereoWav       []byte // nil → no server-side recording
	GeminiLive      bool   // verify Live customer transcripts against recorded audio
	IsManual        bool   // human agent and customer audio, without live AI turns
	// SkipCredits=true: do not deduct this call from the org's prepaid balance.
	SkipCredits bool
	// UserEmail is the agent/admin who initiated the call; recordings are saved
	// under a per-user subfolder.
	UserEmail string
	// IsInbound means the call started without a lead; post-call analysis should
	// extract customer details and attach the transcript to a lead when possible.
	IsInbound bool
}

// Service handles post-call analysis.
// uploader is a minimal interface so the recording package doesn't need to
// import the storage package directly (avoids any future cycle).
type uploader interface {
	UploadPublic(ctx context.Context, key string, data []byte) (string, error)
}

type Service struct {
	demoStore  webSimDemoStore
	database   *db.DB
	llm        *llm.Provider
	dispatcher *webhook.Dispatcher
	cfg        *config.Config
	log        *zap.Logger
	s3         uploader // nil when S3 is not configured
	oci        uploader // nil when OCI is not configured; takes precedence over S3
	nas        uploader // nil outside test* deployments
}

// New creates a Service.
func New(database *db.DB, llmProvider *llm.Provider, dispatcher *webhook.Dispatcher, cfg *config.Config, log *zap.Logger) *Service {
	return &Service{
		database:   database,
		llm:        llmProvider,
		dispatcher: dispatcher,
		cfg:        cfg,
		log:        log,
	}
}

// SetS3Uploader wires in an S3 client after construction.
func (s *Service) SetS3Uploader(u uploader) { s.s3 = u }

// SetOCIUploader wires in an OCI Object Storage client after construction.
// When set, OCI takes precedence over S3 for recording uploads.
func (s *Service) SetOCIUploader(u uploader) { s.oci = u }

// SetNASUploader wires the NAS selected for a test* deployment.
func (s *Service) SetNASUploader(u uploader) { s.nas = u }

// SaveAndAnalyze runs the full post-call pipeline asynchronously.
// It is fire-and-forget from the WebSocket handler's perspective — call it in a goroutine.
func (s *Service) SaveAndAnalyze(ctx context.Context, req SaveRequest) {
	// Use a background context so cleanup isn't cancelled when the WS connection closes.
	ctx = context.Background()
	if strings.HasPrefix(req.StreamSid, "web_sim_api_") {
		s.saveWebSimDemo(ctx, req)
		return
	}

	// Deduct call duration from the org's prepaid credit balance.
	// Skipped automatically for web-sim calls (CallSid == "") so only real
	// telephony calls are billed. Also skipped when SkipCredits is set
	// (unlimited manual calls for AI-hidden users). Idempotent on the call_sid
	// — if the recording pipeline runs twice for the same call (race between
	// Exotel's "completed" callback and the WS-side finalize), the second call
	// is a no-op.
	if req.CallSid != "" && req.DurationS > 0 && req.OrgID > 0 && !req.SkipCredits {
		if charge, balance, err := s.database.DeductCallCredits(req.OrgID, req.CallSid, float64(req.DurationS)); err != nil {
			s.log.Warn("recording: DeductCallCredits failed",
				zap.String("call_sid", req.CallSid), zap.Error(err))
		} else if charge > 0 {
			s.log.Info("recording: credits deducted",
				zap.String("call_sid", req.CallSid),
				zap.Int64("charge_paise", charge),
				zap.Int64("balance_after_paise", balance),
				zap.Float32("duration_s", req.DurationS))
		}
	} else if req.SkipCredits {
		s.log.Info("recording: skipping credit deduction for unlimited manual call",
			zap.String("call_sid", req.CallSid),
			zap.Int64("org_id", req.OrgID),
			zap.Float32("duration_s", req.DurationS))
	}

	// Resolve campaign name for the recording subfolder.
	campaignName := ""
	if req.CampaignID > 0 && s.database != nil {
		if c, err := s.database.GetCampaignByID(req.CampaignID); err == nil && c != nil {
			campaignName = c.Name
		}
	}

	// 1. Save WAV to disk (if recorded server-side).
	recordingURL := ""
	if len(req.StereoWav) > 0 {
		recordingURL = s.saveWAV(req.StreamSid, req.UserEmail, campaignName, req.StereoWav)
	}
	transcriptJSON, turnCount := historyToTranscript(req.ChatHistory)
	if req.IsManual {
		transcriptJSON = strings.ReplaceAll(transcriptJSON, `"role":"AI"`, `"role":"agent"`)
		if transcriptJSON == "[]" {
			transcriptJSON = `[{"role":"system","text":"Human call"}]`
		}
	}

	// 3. Skip only when there are no turns AND no recording — i.e. truly empty
	//    sessions (immediate disconnect with no audio). When a recording exists
	//    we still persist the row so the call shows up in the Transcripts modal
	//    and the WebM-upload path has a row to attach its URL to. Without this,
	//    calls with audio but no STT/LLM turns silently disappeared from the UI.
	// Browser web-sim calls are always persisted: the browser uploads the
	// actual recording separately and the row must exist for that attachment.
	isWebSim := strings.HasPrefix(req.StreamSid, "web_sim_")
	if turnCount == 0 && recordingURL == "" && !isWebSim {
		s.log.Info("recording: skipping empty transcript",
			zap.String("stream_sid", req.StreamSid),
			zap.Int("raw_turns", len(req.ChatHistory)))
		return
	}
	if isWebSim && turnCount == 0 {
		s.log.Warn("recording: web-sim call has empty chat history",
			zap.String("stream_sid", req.StreamSid),
			zap.Int64("lead_id", req.LeadID),
			zap.Int("raw_turns", len(req.ChatHistory)))
	}

	// 4. Persist transcript row. For browser web-sim calls the browser upload
	// often creates an empty placeholder row before we get here (race). Check
	// for a recent placeholder row for this lead+campaign and populate it
	// instead of creating a second, duplicate row.
	var transcriptID int64
	callSid := strings.TrimSpace(req.CallSid)
	if callSid == "" {
		callSid = strings.TrimSpace(req.StreamSid)
	}
	var placeholder *db.Transcript
	if callSid != "" {
		placeholder, _ = s.database.GetTranscriptByCallSid(callSid)
	}
	if placeholder == nil && callSid == "" {
		placeholder, _ = s.database.GetRecentTranscriptForRecordingAttach(req.LeadID, req.CampaignID, time.Now().Add(-5*time.Minute))
	}
	if placeholder != nil && string(placeholder.Transcript) == "[]" {
		if err := s.database.UpdateCallTranscriptContents(placeholder.ID, transcriptJSON, req.DurationS, req.TTSLanguage); err != nil {
			s.log.Error("recording: failed to populate placeholder transcript", zap.Int64("transcript_id", placeholder.ID), zap.Error(err))
			// Fall through to insert a fresh row.
		} else {
			transcriptID = placeholder.ID
			// If finalizeCall produced a server-side WAV and the placeholder only
			// has the browser webm, overwrite with the higher-quality WAV.
			if recordingURL != "" && placeholder.RecordingURL != recordingURL {
				if err := s.database.UpdateCallTranscriptRecording(placeholder.ID, recordingURL); err != nil {
					s.log.Warn("recording: failed to update placeholder recording URL", zap.Int64("transcript_id", placeholder.ID), zap.Error(err))
				}
			}
			s.log.Info("recording: populated placeholder transcript",
				zap.Int64("transcript_id", transcriptID),
				zap.Int("turn_count", turnCount),
				zap.Float32("duration_s", req.DurationS))
		}
	}
	if transcriptID == 0 {
		var err error
		transcriptID, err = s.database.SaveCallTranscriptWithCallSid(req.LeadID, req.CampaignID, req.OrgID, callSid, transcriptJSON, recordingURL, req.TTSLanguage, req.DurationS)
		if err != nil {
			s.log.Error("recording: SaveCallTranscript failed", zap.Error(err))
			return
		}
		s.log.Info("recording: transcript saved",
			zap.Int64("transcript_id", transcriptID),
			zap.Int("turn_count", turnCount),
			zap.Float32("duration_s", req.DurationS))
	}

	if req.IsInbound {
		if err := s.database.UpdateCallTranscriptDirection(transcriptID, "inbound"); err != nil {
			s.log.Warn("recording: mark inbound transcript failed", zap.Int64("transcript_id", transcriptID), zap.Error(err))
		}
	}

	audioTranscribed := false
	if len(req.StereoWav) > 0 {
		history, err := s.transcribeCallAudio(ctx, req.StereoWav, req.IsManual)
		if err != nil {
			s.log.Warn("recording: audio transcription failed; retaining live transcript", zap.Error(err))
		} else {
			corrected, _ := historyToTranscript(history)
			if req.IsManual {
				corrected = strings.ReplaceAll(corrected, `"role":"AI"`, `"role":"agent"`)
			}
			if err := s.database.UpdateCallTranscriptText(transcriptID, corrected); err != nil {
				s.log.Warn("recording: save audio transcription failed", zap.Error(err))
			} else {
				audioTranscribed = true
			}
			if req.IsManual || len(req.ChatHistory) == 0 {
				req.ChatHistory = history
			}
		}
	}
	// Persist the live transcript first so the dashboard is not held up by a
	// second model request. Store audio corrections as review suggestions only;
	// automated lead extraction, dispositions and confirmations use live text.
	if req.GeminiLive && !audioTranscribed {
		_, suggestions, err := s.verifyCustomerTranscript(ctx, req.ChatHistory, req.StereoWav)
		if err != nil {
			s.log.Warn("recording: customer audio verification failed; keeping live transcript", zap.Error(err))
		} else if len(suggestions) > 0 {
			correctedJSON, _ := historyToTranscriptWithSuggestions(req.ChatHistory, suggestions)
			if err := s.database.UpdateCallTranscriptText(transcriptID, correctedJSON); err != nil {
				s.log.Warn("recording: failed to save verified customer transcript", zap.Error(err))
			} else {
				s.log.Info("recording: saved customer transcript suggestions for review", zap.Int64("transcript_id", transcriptID), zap.Int("suggested_turns", len(suggestions)))
			}
		}
	}

	if req.IsInbound && req.LeadID == 0 && s.llm != nil && len(req.ChatHistory) > 0 {
		if leadID, phone, err := s.upsertInboundLead(ctx, req.OrgID, transcriptID, req.ChatHistory, req.LeadPhone); err != nil {
			s.log.Warn("recording: inbound lead extraction failed", zap.Error(err))
		} else if leadID > 0 {
			req.LeadID = leadID
			if phone != "" {
				req.LeadPhone = phone
			}
			s.log.Info("recording: inbound transcript attached to lead",
				zap.Int64("transcript_id", transcriptID),
				zap.Int64("lead_id", leadID))
		}
	}

	// 4. Run Gemini analysis (non-critical — log and continue on failure).
	//
	// Skip analysis entirely for very short / one-sided calls: a 2-3 second
	// hang-up or a no-reply greeting has nothing meaningful to analyze, and
	// asking Gemini to score it tends to produce inflated 4/5 + positive
	// because Gemini judges the agent's intro instead of the call outcome.
	// Skipping means no call_reviews row is saved, so the UI's conclusion
	// card naturally stays hidden for these calls.
	userTurns := 0
	for _, m := range req.ChatHistory {
		if strings.EqualFold(m.Role, "user") {
			userTurns++
		}
	}
	options := db.DefaultDispositionOptions()
	if req.CampaignID > 0 {
		if configured, err := s.database.GetCampaignDispositionOptions(req.OrgID, req.CampaignID); err == nil && len(configured) > 0 {
			options = configured
		}
	}
	shouldAnalyze := s.llm != nil && len(req.ChatHistory) > 0 && userTurns >= 1

	review := &db.CallReview{
		TranscriptID: transcriptID,
		OrgID:        req.OrgID,
		LeadID:       req.LeadID,
		Sentiment:    "neutral",
		CallOutcome:  callOutcomePending,
	}
	analyzed := false
	var disposition *analysis
	if shouldAnalyze {
		if a, err := s.analyzeCall(ctx, req.ChatHistory, options); err != nil {
			s.log.Warn("recording: Gemini analysis failed", zap.Error(err))
		} else {
			review.QualityScore = a.QualityScore
			review.Sentiment = a.Sentiment
			review.AppointmentBooked = a.AppointmentBooked
			review.CallOutcome = a.CallOutcome
			review.FailureReason = a.FailureReason
			review.WhatWentWell = a.WhatWentWell
			review.WhatWentWrong = a.WhatWentWrong
			review.Summary = a.Summary
			review.Insights = a.Insights
			review.PromptImprovementSuggestion = a.PromptImprovementSuggestion
			disposition = a
			analyzed = true
		}
	} else if userTurns == 0 && !req.IsManual {
		disposition = &analysis{
			DispositionCode: "no_answer",
			Summary:         "The customer did not respond during the call.",
			Sentiment:       "neutral",
			Confidence:      1,
			NextAction:      "Retry the call at an appropriate time.",
		}
	} else {
		s.log.Info("recording: skipping Gemini analysis (short/one-sided)",
			zap.Int64("transcript_id", transcriptID),
			zap.Float32("duration_s", req.DurationS),
			zap.Int("user_turns", userTurns))
	}

	// 5. Save call review only when Gemini actually produced commentary.
	// Saving an empty-default row would render in the UI as a misleading
	// "0/5 neutral / no appointment" card with no real conclusion.
	if analyzed {
		if err := s.database.SaveCallReview(review); err != nil {
			s.log.Error("recording: SaveCallReview failed", zap.Error(err))
		}
	}
	if disposition != nil {
		callLogID, _ := s.database.GetCallLogIDByCallSid(callSid)
		if err := s.database.SaveAICallDisposition(db.AICallDisposition{
			OrgID: req.OrgID, CampaignID: req.CampaignID, LeadID: req.LeadID,
			CallLogID: callLogID, TranscriptID: transcriptID, CallSid: callSid,
			AgentUserID: req.UserID, Code: disposition.DispositionCode,
			Summary: disposition.Summary, Sentiment: disposition.Sentiment,
			Confidence: disposition.Confidence, Objections: disposition.Objections,
			NextAction: disposition.NextAction,
		}); err != nil {
			s.log.Error("recording: SaveAICallDisposition failed", zap.Error(err))
		}
	}

	if disposition == nil && req.IsManual {
		if err := s.database.CompleteCallingLead(req.OrgID, req.LeadID, callSid, "Contacted"); err != nil {
			s.log.Warn("recording: complete manual lead status failed", zap.Error(err))
		}
	}

	// 6. Auto-DND if clearly negative + "do not call" intent.
	if review.Sentiment == "negative" && req.LeadPhone != "" && containsDNC(req.ChatHistory) {
		if err := s.database.AddDNDNumber(req.OrgID, req.LeadPhone, "auto: negative sentiment + DNC intent"); err != nil {
			s.log.Warn("recording: auto-DND failed", zap.Error(err))
		} else {
			s.log.Info("recording: auto-added to DND", zap.String("phone", req.LeadPhone))
		}
	}

	// 7. Persist exact-session results before delivering the completion event.
	completion := map[string]any{
		"transcript_id":      transcriptID,
		"lead_id":            req.LeadID,
		"campaign_id":        req.CampaignID,
		"duration_s":         req.DurationS,
		"sentiment":          review.Sentiment,
		"appointment_booked": review.AppointmentBooked,
		"call_outcome":       review.CallOutcome,
		"disposition":        effectiveDispositionCode(disposition),
	}

	if s.dispatcher != nil {
		s.dispatcher.Dispatch(ctx, req.OrgID, "call.completed", completion)
	}

	// 8. Send WA appointment confirmation if appointment was booked.
	if review.AppointmentBooked && req.LeadPhone != "" {
		s.sendAppointmentConfirmation(ctx, req.OrgID, req.LeadPhone, req.AgentName)
	}

	s.log.Info("recording: post-call processing complete",
		zap.Int64("transcript_id", transcriptID),
		zap.String("sentiment", review.Sentiment),
		zap.Bool("appointment_booked", review.AppointmentBooked),
		zap.String("call_outcome", review.CallOutcome),
	)
}

// ── WAV saving ────────────────────────────────────────────────────────────────

func (s *Service) saveWAV(streamSid, userEmail, campaignName string, data []byte) string {
	filename := fmt.Sprintf("%s_%d.wav", sanitize(streamSid), time.Now().UnixMilli())

	// Build the object key once; OCI and S3 use the same key layout.
	userDir := ""
	if userEmail != "" {
		userDir = sanitizeForPath(userEmail)
	}
	campaignDir := ""
	if campaignName != "" {
		campaignDir = sanitizeForPath(campaignName)
	}
	objectKey := "recordings/" + filename
	if userDir != "" {
		objectKey = "recordings/" + userDir + "/" + filename
		if campaignDir != "" {
			objectKey = "recordings/" + userDir + "/" + campaignDir + "/" + filename
		}
	}

	// NAS is configured only for test* deployments and must take precedence.
	if s.nas != nil {
		publicURL, err := s.nas.UploadPublic(context.Background(), objectKey, data)
		if err != nil {
			s.log.Warn("recording: NAS upload failed", zap.Error(err))
		} else {
			s.log.Info("recording: uploaded to NAS", zap.String("url", publicURL))
			return publicURL
		}
	}

	// OCI takes precedence when configured for a non-test deployment.
	if s.oci != nil {
		publicURL, err := s.oci.UploadPublic(context.Background(), objectKey, data)
		if err != nil {
			s.log.Warn("recording: OCI upload failed", zap.Error(err))
			// Fall through to S3 or local save.
		} else {
			s.log.Info("recording: uploaded to OCI", zap.String("url", publicURL))
			return publicURL
		}
	}

	if s.s3 != nil {
		publicURL, err := s.s3.UploadPublic(context.Background(), objectKey, data)
		if err != nil {
			s.log.Warn("recording: S3 upload failed", zap.Error(err))
			// Fall through to local save.
		} else {
			s.log.Info("recording: uploaded to S3", zap.String("url", publicURL))
			return publicURL
		}
	}

	if s.cfg.RecordingsDir == "" {
		return ""
	}

	// Segregate recordings into per-user folders when the initiating agent's
	// email is known. Fall back to the root recordings directory otherwise.
	baseDir := s.cfg.RecordingsDir
	urlPrefix := "/api/recordings/"
	if userEmail != "" {
		userDir := sanitizeForPath(userEmail)
		baseDir = filepath.Join(baseDir, userDir)
		urlPrefix = "/api/recordings/" + userDir + "/"
		if campaignName != "" {
			campaignDir := sanitizeForPath(campaignName)
			baseDir = filepath.Join(baseDir, campaignDir)
			urlPrefix = urlPrefix + campaignDir + "/"
		}
	}

	if err := os.MkdirAll(baseDir, 0755); err != nil {
		s.log.Warn("recording: mkdir failed", zap.Error(err))
		return ""
	}
	path := filepath.Join(baseDir, filename)
	if err := os.WriteFile(path, data, 0644); err != nil {
		s.log.Warn("recording: WriteFile failed", zap.Error(err))
		return ""
	}
	return urlPrefix + filename
}

// ── Gemini analysis ───────────────────────────────────────────────────────────

// Analysis is the exported view of the LLM scoring output. Used by the API
// layer's on-demand conclusion endpoint without importing internal types.
type Analysis = analysis

type analysis struct {
	QualityScore                float64 `json:"quality_score"`
	Sentiment                   string  `json:"sentiment"`
	AppointmentBooked           bool    `json:"appointment_booked"`
	CallOutcome                 string  `json:"call_outcome"`
	FailureReason               string  `json:"failure_reason"`
	WhatWentWell                string  `json:"what_went_well"`
	WhatWentWrong               string  `json:"what_went_wrong"`
	Summary                     string  `json:"summary"`
	Insights                    string  `json:"insights"`
	PromptImprovementSuggestion string  `json:"prompt_improvement_suggestion"`
	DispositionCode             string  `json:"disposition_code"`
	Confidence                  float64 `json:"confidence"`
	Objections                  string  `json:"objections"`
	NextAction                  string  `json:"next_action"`
}

// AnalyzeCall is the public wrapper around analyzeCall. Used by the API
// layer to (re)generate a call conclusion on demand when the post-call
// pipeline skipped it (short/one-sided call) or the operator hits a
// "Regenerate" button. Keeps the same prompt and parsing as the post-call
// path so the conclusion card stays consistent regardless of who triggered it.
func (s *Service) AnalyzeCall(ctx context.Context, history []llm.ChatMessage) (*Analysis, error) {
	return s.analyzeCall(ctx, history, db.DefaultDispositionOptions())
}

func (s *Service) AnalyzeCallForCampaign(ctx context.Context, orgID, campaignID int64, history []llm.ChatMessage) (*Analysis, error) {
	options, err := s.database.GetCampaignDispositionOptions(orgID, campaignID)
	if err != nil || len(options) == 0 {
		options = db.DefaultDispositionOptions()
	}
	return s.analyzeCall(ctx, history, options)
}

// Strict prompt: every prose field MUST be populated (never empty, never
// omitted), score MUST be an integer 1-5, and the analysis is always written
// in English regardless of the transcript language.
//
// Crucially, the score must reflect CALL OUTCOME (did the customer engage and
// move toward an appointment?), not just agent technique. A 3-second one-sided
// greeting where the customer never spoke is a FAILED call and must score
// 1-2 with neutral sentiment — regardless of how well the AI delivered its
// intro. Previously Gemini was scoring these 4/5 + positive because it judged
// the agent's performance instead of the call outcome.
const analysisSystemPrompt = `You are a sales call quality analyst scoring CALL OUTCOME, not agent technique. Analyze the provided transcript and return ONLY a JSON object with EVERY field populated in English (no nulls, no empty strings, no omitted keys):

SCORING RULES — apply STRICTLY:
- If the customer never spoke (0 user turns / only the AI delivered a greeting): "quality_score" must be 1 or 2, "sentiment" must be "neutral", "appointment_booked" must be false. The customer's silence is the call outcome — never call this "positive" no matter how well the agent introduced themselves.
- If the customer spoke only 1-2 short words ("hello", "yes", "ok") and the call ended: score 2. Sentiment "neutral".
- If the customer engaged but refused or pushed back: score 2-3. Sentiment "negative" or "annoyed" depending on tone.
- If the customer engaged and the conversation progressed but no booking happened: score 3-4. Sentiment based on customer's actual tone.
- Only score 5 when an appointment was booked AND the customer sounded positive.

FIELDS:
- "quality_score": integer 1-5 only (NEVER outside 1-5)
- "sentiment": "positive" | "neutral" | "negative" | "annoyed" — measure the CUSTOMER's tone, not the agent's
- "appointment_booked": true or false (true only if a specific date/time was confirmed)
- "call_outcome": exactly one of "appointment_booked", "not_interested", or "pending"
  - "appointment_booked": use only when a specific date/time was confirmed
  - "not_interested": use only when the customer clearly and completely rejects the offer, asks not to be called, or explicitly ends the sales conversation
  - "pending": use when the call drops, ends early, has only a greeting/ambiguous answer, needs follow-up, or finishes without a clear acceptance or clear rejection. A bare "no" answering an unrelated question is not enough for "not_interested"
- "failure_reason": 1 sentence in English on why the call didn't convert; if it did, write "N/A — appointment booked". For no-reply calls, write e.g. "Customer did not respond after greeting — likely hung up or wrong number"
- "what_went_well": 1-2 sentences in English on what the agent did right. If nothing meaningful happened (no reply), say "Agent delivered greeting clearly but had no chance to engage the customer"
- "what_went_wrong": 1-2 sentences on what the agent could improve. For no-reply calls, say "No opportunity to engage — call ended before any customer interaction"
- "summary": 2-4 short sentences covering what was discussed, objections raised, and the agreed next action. Reference what specifically happened in THIS transcript. Record only requirements the customer clearly stated in direct response to a question. Ignore background voices, other people near the phone, TV/radio, and one-off remarks unrelated to the conversation — never present them as the customer's interest or requirement
- "insights": 1 coaching insight in English for next time
- "prompt_improvement_suggestion": 1 specific, actionable instruction to add to the AI system prompt to improve future calls of this kind
- "disposition_code": exactly one code from the allowed list supplied with the transcript
- "confidence": number from 0 to 1 representing confidence in the disposition
- "objections": concise objections raised by the customer, or "None"
- "next_action": state the agreed follow-up action and exact date/time only if explicitly spoken. Preserve relative dates as spoken; do not guess a calendar date or timezone. If no follow-up was agreed, start with "No follow-up agreed." and clearly distinguish any recommended next action from an agreement.

The transcript may be in any language (Telugu, Hindi, English, etc.); ALWAYS write your analysis fields in English regardless of the transcript language. Reference specific things from THIS transcript — never write generic filler.

Return ONLY valid JSON. No markdown, no explanation. Keep each string under 240 chars.`

func (s *Service) analyzeCall(ctx context.Context, history []llm.ChatMessage, options []db.DispositionOption) (*analysis, error) {
	return s.analyzeCallWithPrompt(ctx, history, options, analysisSystemPrompt, 1500)
}

// Demo analysis retains the dial scoring rules while allowing a complete narrative.
const demoAnalysisSystemPrompt = analysisSystemPrompt + `

DEMO REPORT SUMMARY OVERRIDE: The summary field is exempt from the 240-character limit above. Write a detailed, factual account in 2-3 short paragraphs (roughly 100-180 words when supported by the conversation; up to 1800 characters). Cover the reason for the call, customer needs and questions, agent answers, concerns or objections, the final decision, and agreed next steps including any explicitly confirmed appointment details. Clearly distinguish an agent proposal from a customer agreement. For a short or incomplete call, report only what occurred; do not pad, repeat, invent details, or claim unspoken objections. Other fields and scoring rules remain unchanged. Return the same JSON fields.`

func (s *Service) analyzeCallWithPrompt(ctx context.Context, history []llm.ChatMessage, options []db.DispositionOption, systemPrompt string, maxTokens int32) (*analysis, error) {
	transcript := formatTranscript(history)
	allowed := make([]string, 0, len(options))
	for _, option := range options {
		if option.IsActive || option.ID == 0 {
			allowed = append(allowed, fmt.Sprintf("%s (%s)", option.Code, option.Label))
		}
	}
	userMsg := llm.ChatMessage{Role: "user", Text: "Allowed disposition codes: " + strings.Join(allowed, ", ") + "\n\nAnalyze this call transcript:\n\n" + transcript}

	// 1500 tokens is enough for the 8-key JSON object including 200-char
	// strings each. The previous 512 cap truncated mid-key, causing every
	// post-call analysis to fail JSON parsing → all reviews saved with
	// quality_score=0, sentiment="neutral" defaults. Issue: empty insight
	// columns in the Call Insights tab.
	raw, err := s.llm.GenerateResponse(ctx, systemPrompt, []llm.ChatMessage{userMsg}, maxTokens)
	if err != nil {
		return nil, err
	}

	// Strip markdown fences if Gemini wraps in ```json ... ```
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		raw = raw[strings.Index(raw, "\n")+1:]
		raw = strings.TrimSuffix(strings.TrimSpace(raw), "```")
	}

	var a analysis
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, fmt.Errorf("analysis JSON parse: %w (raw: %s)", err, raw[:min(len(raw), 200)])
	}
	// Clamp quality_score to the 0-5 scale the UI expects.
	if a.QualityScore < 0 {
		a.QualityScore = 0
	}
	if a.QualityScore > 5 {
		a.QualityScore = 5
	}
	if a.Sentiment == "" {
		a.Sentiment = "neutral"
	}
	normalizeCallOutcome(&a)
	normalizeDisposition(&a, options)
	return &a, nil
}

func normalizeDisposition(a *analysis, options []db.DispositionOption) {
	allowed := make(map[string]bool, len(options))
	for _, option := range options {
		if option.IsActive || option.ID == 0 {
			allowed[option.Code] = true
		}
	}
	a.DispositionCode = strings.ToLower(strings.TrimSpace(a.DispositionCode))
	if !allowed[a.DispositionCode] {
		fallback := ""
		switch a.CallOutcome {
		case callOutcomeAppointmentBooked:
			fallback = "appointment_booked"
		case callOutcomeNotInterested:
			fallback = "not_interested"
		default:
			fallback = "callback"
		}
		if allowed[fallback] {
			a.DispositionCode = fallback
		} else {
			a.DispositionCode = ""
			for _, option := range options {
				if allowed[option.Code] {
					a.DispositionCode = option.Code
					break
				}
			}
		}
	}
	if a.Confidence < 0 {
		a.Confidence = 0
	}
	if a.Confidence > 1 {
		a.Confidence = 1
	}
	if a.Confidence == 0 {
		a.Confidence = 0.5
	}
}

func effectiveDispositionCode(a *analysis) string {
	if a == nil {
		return ""
	}
	return a.DispositionCode
}

const (
	callOutcomeAppointmentBooked = "appointment_booked"
	callOutcomeNotInterested     = "not_interested"
	callOutcomePending           = "pending"
)

func normalizeCallOutcome(a *analysis) {
	if a.AppointmentBooked {
		a.CallOutcome = callOutcomeAppointmentBooked
		return
	}

	switch strings.ToLower(strings.TrimSpace(a.CallOutcome)) {
	case callOutcomeNotInterested:
		a.CallOutcome = callOutcomeNotInterested
	case callOutcomePending:
		a.CallOutcome = callOutcomePending
	default:
		// Missing or unexpected model output must never turn an unfinished call
		// into a rejection. Pending is the safe follow-up state.
		a.CallOutcome = callOutcomePending
	}
}

type inboundLeadExtraction struct {
	FirstName  string `json:"first_name"`
	LastName   string `json:"last_name"`
	Phone      string `json:"phone"`
	Interest   string `json:"interest"`
	Company    string `json:"company"`
	Status     string `json:"status"`
	FollowNote string `json:"follow_up_note"`
}

const inboundLeadExtractionPrompt = `Extract CRM lead details from an inbound receptionist call.
Return ONLY a valid JSON object with these exact keys:
- "first_name": string
- "last_name": string
- "phone": string, preferably E.164 if clearly available, otherwise the exact spoken number
- "interest": short customer requirement
- "company": customer company if mentioned, else empty
- "status": one of "new", "Qualified", "Appointment Booked", "Not Interested"
- "follow_up_note": one concise CRM note
If a field was not provided, use an empty string. Do not invent details.`

func (s *Service) upsertInboundLead(ctx context.Context, orgID, transcriptID int64, history []llm.ChatMessage, fallbackPhone string) (int64, string, error) {
	raw, err := s.llm.GenerateResponse(ctx, inboundLeadExtractionPrompt, []llm.ChatMessage{{
		Role: "user",
		Text: "Transcript:\n\n" + formatTranscript(history),
	}}, 900)
	if err != nil {
		return 0, "", err
	}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		raw = raw[strings.Index(raw, "\n")+1:]
		raw = strings.TrimSuffix(strings.TrimSpace(raw), "```")
	}
	var ex inboundLeadExtraction
	if err := json.Unmarshal([]byte(raw), &ex); err != nil {
		return 0, "", fmt.Errorf("inbound extraction JSON parse: %w", err)
	}
	ex.FirstName = strings.TrimSpace(ex.FirstName)
	ex.LastName = strings.TrimSpace(ex.LastName)
	ex.Phone = strings.TrimSpace(ex.Phone)
	fallbackPhone = strings.TrimSpace(fallbackPhone)
	ex.Interest = strings.TrimSpace(ex.Interest)
	ex.Company = strings.TrimSpace(ex.Company)
	ex.Status = strings.TrimSpace(ex.Status)
	ex.FollowNote = strings.TrimSpace(ex.FollowNote)
	applyInboundTranscriptFallback(&ex, history)
	if ex.Phone == "" {
		ex.Phone = fallbackPhone
	}
	if ex.Status == "" {
		ex.Status = "new"
	}
	if err := s.database.UpdateCallTranscriptInboundDetails(transcriptID, ex.FirstName, ex.LastName, ex.Phone, ex.Interest, ex.Status); err != nil {
		s.log.Warn("recording: save inbound transcript details failed", zap.Int64("transcript_id", transcriptID), zap.Error(err))
	}

	var leadID int64
	if ex.Phone != "" {
		if existing, err := s.database.GetLeadByPhoneOrg(ex.Phone, orgID, nil, false); err != nil {
			return 0, ex.Phone, err
		} else if existing != nil {
			leadID = existing.ID
			first := coalesceString(ex.FirstName, existing.FirstName)
			last := coalesceString(ex.LastName, existing.LastName)
			interest := coalesceString(ex.Interest, existing.Interest)
			company := coalesceString(ex.Company, existing.Company)
			if _, err := s.database.UpdateLead(leadID, first, last, existing.Phone, "Inbound Call", interest, company, existing.ExecutiveID, orgID); err != nil {
				return 0, ex.Phone, err
			}
		}
	}
	if leadID == 0 && (ex.FirstName != "" || ex.LastName != "" || ex.Phone != "" || ex.Interest != "" || ex.Company != "") {
		id, err := s.database.CreateLead(ex.FirstName, ex.LastName, ex.Phone, "Inbound Call", ex.Interest, ex.Company, 0, orgID)
		if err != nil {
			s.log.Warn("recording: inbound lead create failed, keeping transcript leadless", zap.Error(err))
			return 0, ex.Phone, nil
		}
		leadID = id
	}
	if leadID > 0 {
		_ = s.database.UpdateLeadDisposition(leadID, ex.Status, ex.FollowNote, "")
		_ = s.database.UpdateCallTranscriptLead(transcriptID, leadID)
	}
	return leadID, ex.Phone, nil
}

func applyInboundTranscriptFallback(ex *inboundLeadExtraction, history []llm.ChatMessage) {
	for _, turn := range history {
		if turn.Role != "user" {
			continue
		}
		text := strings.TrimSpace(turn.Text)
		if text == "" {
			continue
		}
		if ex.Phone == "" {
			if phone := extractPhoneDigits(text); phone != "" {
				ex.Phone = phone
			}
		}
		if name := extractSpokenName(text); name != "" {
			// Later corrections like "Sorry, this is Sri" should win over an
			// earlier misheard name.
			ex.FirstName = name
			ex.LastName = ""
		}
	}
}

func extractPhoneDigits(text string) string {
	var digits strings.Builder
	for _, r := range text {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	raw := digits.String()
	if strings.HasPrefix(raw, "91") && len(raw) == 12 {
		raw = raw[2:]
	}
	if strings.HasPrefix(raw, "0") && len(raw) > 10 {
		raw = strings.TrimPrefix(raw, "0")
	}
	if len(raw) == 10 {
		return raw
	}
	return ""
}

func extractSpokenName(text string) string {
	lower := strings.ToLower(text)
	prefixes := []string{
		"sorry, this is ",
		"sorry this is ",
		"my name is ",
		"this is ",
		"i am ",
		"i'm ",
		"name is ",
	}
	for _, prefix := range prefixes {
		idx := strings.Index(lower, prefix)
		if idx < 0 {
			continue
		}
		rest := strings.TrimSpace(text[idx+len(prefix):])
		if rest == "" {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		name := strings.Trim(fields[0], ".,!?;:\"'()[]{}")
		if name != "" && containsASCIILetter(name) {
			return name
		}
	}
	return ""
}

func containsASCIILetter(s string) bool {
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			return true
		}
	}
	return false
}

func coalesceString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ── WA appointment confirmation ───────────────────────────────────────────────

func (s *Service) sendAppointmentConfirmation(ctx context.Context, orgID int64, phone, agentName string) {
	channels, err := s.database.GetWAChannelConfigsByOrg(orgID)
	if err != nil || len(channels) == 0 {
		return
	}
	ch := channels[0]
	cfg := wa.ChannelConfig{
		Provider:    ch.Provider,
		PhoneNumber: ch.PhoneNumber,
		APIKey:      ch.APIKey,
		AppID:       ch.AppID,
	}
	msg := fmt.Sprintf("Hi! Your appointment has been confirmed. Our representative %s will be in touch shortly.", agentName)
	if err := wa.SendText(ctx, cfg, phone, msg); err != nil {
		s.log.Warn("recording: WA appointment confirmation failed", zap.Error(err))
	}
}

// ── helpers ───────────────────────────────────────────────────────────────────

// historyToTranscript builds the persisted transcript turns in the shape the
// frontend reads and Python's recording_service produces:
//
//	[{"role":"AI","text":"..."}, {"role":"User","text":"..."}]
//
// Role mapping follows the Python code exactly (recording_service.py:38):
//   - internal "model" → "AI"   (agent bubble in TranscriptModal)
//   - everything else  → "User" (customer bubble)
//
// Empty-text turns are skipped — matching Python's `if text:` guard — so a
// row is never saved for a "connected but nothing said" call.
//
// Returns (json_string, turn_count). The caller checks turn_count to decide
// whether to persist (Python: `if transcript_turns: save_call_transcript(...)`).
func historyToTranscript(history []llm.ChatMessage) (string, int) {
	return historyToTranscriptWithSuggestions(history, nil)
}

func historyToTranscriptWithSuggestions(history []llm.ChatMessage, suggestions map[int]string) (string, int) {
	type persistedTurn struct {
		Role          string `json:"role"`
		Text          string `json:"text"`
		SuggestedText string `json:"suggested_text,omitempty"`
	}
	out := make([]persistedTurn, 0, len(history))
	for i, m := range history {
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}
		role := "User"
		if m.Role == "model" {
			role = "AI"
		}
		out = append(out, persistedTurn{Role: role, Text: text, SuggestedText: suggestions[i]})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "[]", 0
	}
	return string(b), len(out)
}

func formatTranscript(history []llm.ChatMessage) string {
	var sb strings.Builder
	for _, m := range history {
		role := "Agent"
		if m.Role == "user" {
			role = "Customer"
		}
		sb.WriteString(role)
		sb.WriteString(": ")
		sb.WriteString(m.Text)
		sb.WriteString("\n")
	}
	return sb.String()
}

var dncKeywords = []string{"do not call", "don't call", "stop calling", "remove me", "not interested", "blocked"}

func containsDNC(history []llm.ChatMessage) bool {
	for _, m := range history {
		if m.Role != "user" {
			continue
		}
		lower := strings.ToLower(m.Text)
		for _, kw := range dncKeywords {
			if strings.Contains(lower, kw) {
				return true
			}
		}
	}
	return false
}

func sanitize(s string) string {
	var b strings.Builder
	for _, c := range s {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteRune(c)
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}

// sanitizeForPath turns an email into a safe directory name.
func sanitizeForPath(s string) string {
	return sanitize(strings.ToLower(s))
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
