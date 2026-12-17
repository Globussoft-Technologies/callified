package recording

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/globussoft/callified-backend/internal/db"
	"go.uber.org/zap"
)

// This deliberately exposes no lead, production transcript, review, activity,
// billing, DND, appointment, or disposition writers to the demo pipeline.
type webSimDemoStore interface {
	GetCampaignByID(int64) (*db.Campaign, error)
	SaveWebSimTranscript(context.Context, db.Transcript) (int64, error)
	GetWebSimTranscript(context.Context, int64, string) (*db.Transcript, error)
	SetWebSimSessionStatus(context.Context, int64, string, string, string) error
	CompleteWebSimSession(context.Context, int64, db.WebSimResult) error
}

func (s *Service) demoRepository() webSimDemoStore {
	if s.demoStore != nil {
		return s.demoStore
	}
	return s.database
}

func (s *Service) saveWebSimDemo(ctx context.Context, req SaveRequest) {
	store := s.demoRepository()
	completed := false
	defer func() {
		if !completed {
			_ = store.SetWebSimSessionStatus(ctx, req.OrgID, req.StreamSid, "failed", "Demo post-call processing failed.")
		}
	}()
	if err := store.SetWebSimSessionStatus(ctx, req.OrgID, req.StreamSid, "processing", ""); err != nil {
		s.log.Error("demo: mark processing failed", zap.Error(err))
		return
	}
	// Optional names/phone numbers are display context, never a real lead.
	req.LeadID, req.LeadPhone, req.IsInbound = 0, "", false
	campaignName := ""
	if req.CampaignID > 0 {
		if campaign, err := store.GetCampaignByID(req.CampaignID); err == nil && campaign != nil {
			campaignName = campaign.Name
		}
	}
	recordingURL := ""
	if len(req.StereoWav) > 0 {
		recordingURL = s.saveWAV(req.StreamSid, req.UserEmail, campaignName, req.StereoWav)
	}
	transcriptJSON, _ := historyToTranscript(req.ChatHistory)
	if len(req.StereoWav) > 0 {
		if history, err := s.transcribeCallAudio(ctx, req.StereoWav, false); err == nil && len(history) > 0 {
			transcriptJSON, _ = historyToTranscript(history)
			// Score and summarize the same verified conversation returned by results.
			req.ChatHistory = history
		} else if err != nil {
			s.log.Warn("demo: audio transcription failed; retaining live text", zap.Error(err))
		}
	}
	transcriptID, err := store.SaveWebSimTranscript(ctx, db.Transcript{
		CallSid: req.StreamSid, OrgID: req.OrgID, CampaignID: req.CampaignID,
		Transcript: []byte(transcriptJSON), RecordingURL: recordingURL, TTSLanguage: req.TTSLanguage, CallDurationS: float64(req.DurationS),
	})
	if err != nil {
		s.log.Error("demo: save isolated transcript failed", zap.Error(err))
		return
	}
	userTurns := 0
	for _, turn := range req.ChatHistory {
		if strings.EqualFold(turn.Role, "user") {
			userTurns++
		}
	}
	review := &db.CallReview{TranscriptID: transcriptID, OrgID: req.OrgID, Sentiment: "neutral", CallOutcome: callOutcomePending}
	analyzed, disposition := false, ""
	if s.llm != nil && userTurns > 0 {
		// Default analysis options avoid the normal accessor's automatic campaign
		// configuration seeding. A demo must not write production configuration.
		if a, err := s.analyzeCallWithPrompt(ctx, req.ChatHistory, db.DefaultDispositionOptions(), demoAnalysisSystemPrompt, 2400); err == nil {
			review.QualityScore, review.Sentiment, review.AppointmentBooked = a.QualityScore, a.Sentiment, a.AppointmentBooked
			review.CallOutcome, review.FailureReason = a.CallOutcome, a.FailureReason
			review.WhatWentWell, review.WhatWentWrong, review.Summary = a.WhatWentWell, a.WhatWentWrong, a.Summary
			review.Insights, review.PromptImprovementSuggestion = a.Insights, a.PromptImprovementSuggestion
			analyzed, disposition = true, effectiveDispositionCode(a)
		} else {
			s.log.Warn("demo: analysis failed", zap.Error(err))
		}
	} else if userTurns == 0 {
		disposition = "no_answer"
	}
	result, err := s.completeWebSim(ctx, req, transcriptID, review, analyzed, userTurns, disposition)
	if err != nil {
		s.log.Error("demo: persist results failed", zap.Error(err))
		return
	}
	completed = true
	if s.dispatcher != nil {
		payload := struct {
			db.WebSimResult
			LeadID int64 `json:"lead_id"`
		}{WebSimResult: *result}
		s.dispatcher.Dispatch(ctx, req.OrgID, "call.completed", payload)
	}
}

func (s *Service) completeWebSim(ctx context.Context, req SaveRequest, transcriptID int64, review *db.CallReview, analyzed bool, userTurns int, disposition string) (*db.WebSimResult, error) {
	// Reload the final persisted transcript: audio verification may have corrected
	// it after the live history was initially saved.
	transcript, err := s.demoRepository().GetWebSimTranscript(ctx, req.OrgID, req.StreamSid)
	if err != nil {
		return nil, fmt.Errorf("load final transcript: %w", err)
	}
	if transcript == nil || transcript.ID != transcriptID || transcript.OrgID != req.OrgID || transcript.CampaignID != req.CampaignID || transcript.CallSid != req.StreamSid {
		return nil, fmt.Errorf("web-sim transcript identity mismatch")
	}
	result := webSimResult(req, transcript, review, analyzed, userTurns, disposition)
	if err := s.demoRepository().CompleteWebSimSession(ctx, req.OrgID, result); err != nil {
		return nil, fmt.Errorf("save final session result: %w", err)
	}
	return &result, nil
}

func webSimResult(req SaveRequest, transcript *db.Transcript, review *db.CallReview, analyzed bool, userTurns int, disposition string) db.WebSimResult {
	turns := json.RawMessage(transcript.Transcript)
	if len(turns) == 0 || !json.Valid(turns) {
		turns = json.RawMessage(`[]`)
	}
	result := db.WebSimResult{
		IsDemo: true, TranscriptSource: "web_sim", Language: transcript.TTSLanguage, LeadVerdict: "unknown",
		StreamSid: req.StreamSid, CampaignID: req.CampaignID, UserID: req.UserID,
		ClientReference: req.ClientReference, Status: "completed", Ready: true,
		TranscriptID: transcript.ID, Transcript: turns, RecordingURL: transcript.RecordingURL,
		RecordingAvailable: transcript.RecordingURL != "", DurationS: req.DurationS,
		Sentiment: review.Sentiment, CallOutcome: review.CallOutcome,
		AppointmentBooked: review.AppointmentBooked, Disposition: disposition, AnalysisStatus: "failed",
	}
	if analyzed {
		result.Score, result.QualityScore = &review.QualityScore, &review.QualityScore
		result.WhatWentWell, result.WhatWentWrong = review.WhatWentWell, review.WhatWentWrong
		result.LeadVerdict = demoLeadVerdict(disposition, review)
		result.AnalysisStatus = "completed"
		result.Summary = review.Summary
		result.Conclusion = review
	} else if userTurns == 0 {
		result.LeadVerdict = "no_answer"
		result.AnalysisStatus = "no_speech"
		result.Summary = "The session ended without customer speech."
	}
	return result
}

// A demo-only classification; it is never applied to a CRM/Callified lead.
func demoLeadVerdict(disposition string, review *db.CallReview) string {
	if review.AppointmentBooked {
		return "interested"
	}
	switch strings.ToLower(strings.TrimSpace(disposition)) {
	case "interested", "qualified":
		return "interested"
	case "not_interested", "do_not_call", "dnd", "not_qualified":
		return "not_interested"
	case "callback", "follow_up":
		return "follow_up"
	case "no_answer", "busy":
		return "no_answer"
	}
	return "unknown"
}
