package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"net/url"
	"time"

	"github.com/globussoft/callified-backend/internal/db"
)

var errResetEmailUnavailable = errors.New("password reset email is unavailable")

func validResetTokenFormat(token string) bool {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil && len(decoded) == 32
}

func (s *Server) sendPasswordReset(ctx context.Context, userID int64, admin *db.AdminResetRequest) error {
	appURL, err := url.Parse(s.cfg.AppURL)
	if !s.emailSvc.Configured() || err != nil || appURL.Host == "" ||
		(appURL.Scheme != "https" && appURL.Scheme != "http") || appURL.User != nil {
		return errResetEmailUnavailable
	}
	rb := make([]byte, 32)
	if _, err := rand.Read(rb); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(rb)
	id, recipient, err := s.db.IssueResetToken(ctx, userID, token, admin)
	if err != nil {
		return err
	}
	link := appURL.JoinPath("reset-password")
	link.RawQuery, link.Fragment = "", url.Values{"token": {token}}.Encode()
	body := fmt.Sprintf(`<h2>Reset your Callified password</h2>
<p>We received a request to reset your password.</p>
<p><a href="%s">Reset password</a></p>
<p>This link expires in one hour. If you didn't expect this email, you can ignore it.</p>`, html.EscapeString(link.String()))
	if err := s.emailSvc.Send(recipient, "Reset your password - Callified AI", body); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if cleanupErr := s.db.InvalidateResetToken(cleanup, id); cleanupErr != nil {
			s.logger.Sugar().Errorw("could not invalidate undelivered reset", "user_id", userID, "err", cleanupErr)
		}
		return fmt.Errorf("%w: %v", errResetEmailUnavailable, err)
	}
	return nil
}
