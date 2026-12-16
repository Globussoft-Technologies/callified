package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/globussoft/callified-backend/internal/db"
	"github.com/globussoft/callified-backend/internal/dial"
	"go.uber.org/zap"
)

type webSimSessionStore interface {
	CreateWebSimSession(context.Context, db.WebSimSession) error
	GetWebSimSession(context.Context, int64, string) (*db.WebSimSession, error)
}

func (s *Server) webSimStore() webSimSessionStore {
	if s.webSimSessions != nil {
		return s.webSimSessions
	}
	return s.db
}

// GET /api/web-sim/{stream_sid}/result returns only this organisation's exact session.
func (s *Server) getWebSimResult(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ac := getAuth(r)
	apiKey := strings.HasPrefix(ac.Email, "apikey:")
	if !apiKey && !s.requireAnyPermission(w, r, "calls.browser_call", "calls.transcripts") {
		return
	}
	stream := r.PathValue("stream_sid")
	if !strings.HasPrefix(stream, "web_sim_api_") || len(stream) > 128 {
		writeError(w, http.StatusBadRequest, "invalid stream_sid")
		return
	}
	session, err := s.webSimStore().GetWebSimSession(r.Context(), ac.OrgID, stream)
	if err != nil {
		s.logger.Warn("web-sim result lookup failed", zap.Error(err))
		writeError(w, http.StatusInternalServerError, "could not fetch session results")
		return
	}
	if session == nil || (!apiKey && ac.Role != db.RoleAdmin && !s.isSuperAdmin(ac.Email) && session.UserID != ac.UserID) {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	if len(session.Result) > 0 {
		if !json.Valid(session.Result) {
			writeError(w, http.StatusInternalServerError, "session result unavailable")
			return
		}
		writeJSON(w, http.StatusOK, session.Result)
		return
	}
	status := session.Status
	if status == "created" && time.Since(session.CreatedAt) > dial.WebSimTicketTTL {
		status = "expired"
	}
	code := http.StatusAccepted
	if status == "failed" || status == "expired" {
		code = http.StatusOK
	} else {
		w.Header().Set("Retry-After", "2")
	}
	writeJSON(w, code, db.WebSimResult{
		IsDemo: true, TranscriptSource: "web_sim", LeadVerdict: "unknown",
		StreamSid: session.StreamSid, CampaignID: session.CampaignID, UserID: session.UserID,
		ClientReference: session.ClientReference, Status: status, Transcript: json.RawMessage(`[]`), Error: session.Error,
	})
}
