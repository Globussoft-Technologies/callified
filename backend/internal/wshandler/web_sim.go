package wshandler

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/globussoft/callified-backend/internal/dial"
	rstore "github.com/globussoft/callified-backend/internal/redis"
)

func (h *Handler) consumeWebSimSession(r *http.Request, q url.Values) (rstore.PendingCallInfo, error) {
	claims, err := dial.VerifyWebSimTicket(h.cfg.JWTSecret, q.Get("ticket"), q.Get("stream_sid"))
	if err != nil {
		return rstore.PendingCallInfo{}, err
	}
	info, ok := h.store.TakePendingCall(r.Context(), claims.Subject)
	if !ok || info.OrgID != claims.OrgID || info.UserID != claims.UserID {
		return rstore.PendingCallInfo{}, fmt.Errorf("web-sim session unavailable")
	}
	if h.db != nil {
		user, err := h.db.GetUserByEmail(info.UserEmail)
		if err != nil || user == nil || !user.IsActive || user.ID != claims.UserID || user.OrgID != claims.OrgID {
			return rstore.PendingCallInfo{}, fmt.Errorf("web-sim user unavailable")
		}
	}
	return info, nil
}

func applyWebSimContext(sess *CallSession, info rstore.PendingCallInfo) {
	sess.VerifiedWebSim = true
	sess.ClientReference = info.ClientReference
	sess.IsWebSim = true
	sess.IsExotel = false
	sess.UseUlaw = false
	sess.OrgID = info.OrgID
	sess.UserID = info.UserID
	sess.UserEmail = info.UserEmail
	sess.LeadID = 0 // API simulator sessions never attach to actual leads.
	sess.LeadName = info.Name
	sess.LeadPhone = info.Phone
	sess.CampaignID = info.CampaignID
	sess.Interest = info.Interest
	sess.TTSProvider = info.TTSProvider
	sess.TTSVoiceID = info.TTSVoiceID
	sess.Language = info.TTSLanguage
	sess.TTSLanguage = info.TTSLanguage
	sess.MaxCallDurationSeconds = info.MaxCallDurationSeconds
	sess.SkipCredits = true
}
