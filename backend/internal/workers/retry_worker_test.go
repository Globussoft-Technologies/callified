package workers

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/globussoft/callified-backend/internal/db"
	"github.com/globussoft/callified-backend/internal/dial"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type retryTestStore struct {
	retryStore
	enabled               bool
	lookupErr             error
	claimDenied           bool
	claimErr              error
	released              int
	leadLookups, attempts int
}

func (s *retryTestStore) ClaimRetry(int64, int64) (bool, error) {
	return !s.claimDenied && s.claimErr == nil, s.claimErr
}
func (s *retryTestStore) ReleaseRetryClaim(int64, int64) error { s.released++; return nil }
func (s *retryTestStore) GetPendingRetries() ([]db.Retry, error) {
	return []db.Retry{{ID: 1, LeadID: 2, CampaignID: 3, OrgID: 4}}, nil
}
func (s *retryTestStore) CampaignAutoRetriesEnabled(org, campaign int64) (bool, error) {
	if org != 4 || campaign != 3 {
		panic("incorrect campaign scope")
	}
	return s.enabled, s.lookupErr
}
func (s *retryTestStore) GetLeadByID(int64) (*db.Lead, error) {
	s.leadLookups++
	return &db.Lead{ID: 2, OrgID: 4}, nil
}
func (s *retryTestStore) GetCampaignVoiceSettings(int64) (db.VoiceSettings, error) {
	return db.VoiceSettings{}, nil
}
func (s *retryTestStore) IncrRetryAttempt(int64) (bool, error) { s.attempts++; return false, nil }

type retryTestDialer struct {
	calls int
	err   error
}

func (d *retryTestDialer) Initiate(context.Context, dial.CallData) (string, error) {
	d.calls++
	return "call", d.err
}
func TestRetryWorkerRechecksCampaignOptInBeforeDialingQueuedRetry(t *testing.T) {
	for _, tc := range []struct {
		name               string
		enabled            bool
		lookupErr, dialErr error
		calls, attempts    int
	}{
		{name: "disabled pauses queued work"},
		{name: "lookup fails closed", lookupErr: errors.New("database unavailable")},
		{name: "enabled resumes queued work", enabled: true, calls: 1, attempts: 1},
		{name: "credits still pause attempts", enabled: true, dialErr: dial.ErrInsufficientCredits, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &retryTestStore{enabled: tc.enabled, lookupErr: tc.lookupErr}
			dialer := &retryTestDialer{err: tc.dialErr}
			worker := &RetryWorker{db: store, initiator: dialer, log: zap.NewNop()}
			worker.tick(context.Background())
			require.Equal(t, tc.calls, dialer.calls)
			require.Equal(t, tc.attempts, store.attempts)
			if tc.calls == 0 {
				require.Zero(t, store.leadLookups)
			}
		})
	}
}

type claimRetryStore struct {
	*retryTestStore
	mu      sync.Mutex
	claimed bool
}

func (s *claimRetryStore) ClaimRetry(id, org int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claimed {
		return false, nil
	}
	s.claimed = true
	return true, nil
}
func (s *claimRetryStore) GetLeadByID(int64) (*db.Lead, error)  { return &db.Lead{ID: 2, OrgID: 4}, nil }
func (s *claimRetryStore) IncrRetryAttempt(int64) (bool, error) { return false, nil }

type blockingRetryDialer struct {
	mu      sync.Mutex
	calls   int
	entered chan struct{}
	release chan struct{}
}

func (d *blockingRetryDialer) Initiate(context.Context, dial.CallData) (string, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	select {
	case d.entered <- struct{}{}:
	default:
	}
	<-d.release
	return "call", nil
}
func TestOverlappingRetryWorkersDialOnlyOnce(t *testing.T) {
	store := &claimRetryStore{retryTestStore: &retryTestStore{enabled: true}}
	dialer := &blockingRetryDialer{entered: make(chan struct{}, 2), release: make(chan struct{})}
	worker := &RetryWorker{db: store, initiator: dialer, log: zap.NewNop()}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); worker.tick(context.Background()) }()
	<-dialer.entered
	wg.Add(1)
	go func() { defer wg.Done(); worker.tick(context.Background()) }()
	close(dialer.release)
	wg.Wait()
	require.Equal(t, 1, dialer.calls)
}

func TestRetryWorkerDoesNotDialAfterClaimRefused(t *testing.T) {
	for _, tc := range []struct {
		name   string
		denied bool
		err    error
	}{
		{name: "campaign paused since polling", denied: true},
		{name: "retry already claimed by another worker", denied: true},
		{name: "source is not a confirmed AI call", denied: true},
		{name: "claim database error", err: errors.New("database unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &retryTestStore{enabled: true, claimDenied: tc.denied, claimErr: tc.err}
			dialer := &retryTestDialer{}
			worker := &RetryWorker{db: store, initiator: dialer, log: zap.NewNop()}
			worker.tick(context.Background())
			require.Zero(t, dialer.calls)
			require.Zero(t, store.attempts)
		})
	}
}
func TestRetryCreditFailureReleasesClaimWithoutConsumingAttempt(t *testing.T) {
	store := &retryTestStore{enabled: true}
	worker := &RetryWorker{db: store, initiator: &retryTestDialer{err: dial.ErrInsufficientCredits}, log: zap.NewNop()}
	worker.tick(context.Background())
	require.Equal(t, 1, store.released)
	require.Zero(t, store.attempts)
}
