package workers

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"

	"github.com/globussoft/callified-backend/internal/db"
	"github.com/globussoft/callified-backend/internal/dial"
)

// RetryWorker polls the call_retries table every 2 minutes and re-dials pending retries.
type retryStore interface {
	GetPendingRetries() ([]db.Retry, error)
	ClaimRetry(int64, int64) (bool, error)
	ReleaseRetryClaim(int64, int64) error
	CampaignAutoRetriesEnabled(int64, int64) (bool, error)
	GetLeadByID(int64) (*db.Lead, error)
	GetCampaignVoiceSettings(int64) (db.VoiceSettings, error)
	UpdateRetryStatus(int64, string) error
	IncrRetryAttempt(int64) (bool, error)
}
type retryDialer interface {
	Initiate(context.Context, dial.CallData) (string, error)
}

type RetryWorker struct {
	db        retryStore
	initiator retryDialer
	log       *zap.Logger
}

// NewRetryWorker creates a RetryWorker.
func NewRetryWorker(database *db.DB, initiator *dial.Initiator, log *zap.Logger) *RetryWorker {
	return &RetryWorker{db: database, initiator: initiator, log: log}
}

// Run starts the retry loop. Blocks until ctx is cancelled.
func (rw *RetryWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	rw.log.Info("retry_worker: started")
	for {
		select {
		case <-ctx.Done():
			rw.log.Info("retry_worker: stopped")
			return
		case <-ticker.C:
			rw.tick(ctx)
		}
	}
}

func (rw *RetryWorker) tick(ctx context.Context) {
	retries, err := rw.db.GetPendingRetries()
	if err != nil {
		rw.log.Warn("retry_worker: GetPendingRetries", zap.Error(err))
		return
	}
	for _, r := range retries {
		if ctx.Err() != nil {
			return
		}
		// Recheck each row because the campaign may be disabled after polling.
		enabled, err := rw.db.CampaignAutoRetriesEnabled(r.OrgID, r.CampaignID)
		if err != nil {
			rw.log.Warn("retry_worker: retry setting lookup failed", zap.Error(err))
			continue
		}
		if !enabled {
			continue
		}
		lead, err := rw.db.GetLeadByID(r.LeadID)
		if err != nil || lead == nil || lead.OrgID != r.OrgID {
			rw.log.Warn("retry_worker: lead not found", zap.Int64("lead_id", r.LeadID))
			_ = rw.db.UpdateRetryStatus(r.ID, "exhausted")
			continue
		}

		vs, _ := rw.db.GetCampaignVoiceSettings(r.CampaignID)
		data := dial.CallData{
			LeadID:                 lead.ID,
			LeadName:               lead.FirstName + " " + lead.LastName,
			LeadPhone:              lead.Phone,
			CampaignID:             r.CampaignID,
			OrgID:                  r.OrgID,
			Interest:               lead.Interest,
			TTSProvider:            vs.TTSProvider,
			TTSVoiceID:             vs.TTSVoiceID,
			TTSLanguage:            vs.TTSLanguage,
			MaxCallDurationSeconds: vs.MaxCallDurationSeconds,
		}

		claimed, err := rw.db.ClaimRetry(r.ID, r.OrgID)
		if err != nil {
			rw.log.Warn("retry_worker: claim failed", zap.Error(err))
			continue
		}
		if !claimed {
			continue
		}
		if ctx.Err() != nil {
			_ = rw.db.ReleaseRetryClaim(r.ID, r.OrgID)
			return
		}
		if _, err := rw.initiator.Initiate(ctx, data); err != nil {
			rw.log.Warn("retry_worker: initiate failed",
				zap.Error(err), zap.Int64("retry_id", r.ID))
			// Insufficient-credits is not transient — burning retry attempts
			// won't help. Stop the whole tick so we don't churn through every
			// pending retry on a zero-balance org.
			if errors.Is(err, dial.ErrInsufficientCredits) {
				_ = rw.db.ReleaseRetryClaim(r.ID, r.OrgID)
				rw.log.Info("retry_worker: pausing tick — org is out of credits",
					zap.Int64("lead_id", r.LeadID))
				return
			}
			exhausted, finishErr := rw.db.IncrRetryAttempt(r.ID)
			if finishErr != nil {
				rw.log.Error("retry_worker: could not finish claimed retry; manual reconciliation required", zap.Int64("retry_id", r.ID), zap.Error(finishErr))
			}
			if exhausted {
				rw.log.Info("retry_worker: exhausted", zap.Int64("lead_id", r.LeadID))
			}
		} else {
			exhausted, finishErr := rw.db.IncrRetryAttempt(r.ID)
			if finishErr != nil {
				rw.log.Error("retry_worker: could not finish claimed retry; manual reconciliation required", zap.Int64("retry_id", r.ID), zap.Error(finishErr))
			}
			if exhausted {
				rw.log.Info("retry_worker: exhausted", zap.Int64("lead_id", r.LeadID))
			}
		}
	}
	if len(retries) > 0 {
		rw.log.Info("retry_worker: processed retries", zap.Int("count", len(retries)))
	}
}
