package db

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

func TestRetryWithoutConfirmedSourceIsNotQueued(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	for _, source := range [][]int64{nil, {0}, {-1}} {
		id, err := d.CreateRetry(2, 3, 4, 3, time.Now(), source...)
		require.NoError(t, err)
		require.Zero(t, id)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRetryInsertChecksAIProvenanceAndTenant(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	next := time.Now()
	for _, rows := range []int64{0, 1} {
		mock.ExpectExec(`INSERT INTO call_retries.*status='active'.*cl.id=\? AND cl.org_id=\? AND cl.campaign_id=\? AND cl.lead_id=\? AND cl.is_ai_call=1`).
			WithArgs(int64(2), int64(3), int64(4), 3, next, int64(9), int64(3), int64(4), int64(9), int64(4), int64(3), int64(2)).
			WillReturnResult(sqlmock.NewResult(rows*7, rows))
		id, err := d.CreateRetry(2, 3, 4, 3, next, 9)
		require.NoError(t, err)
		require.Equal(t, rows*7, id)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRetryEnqueueRetriesOnlyRolledBackDeadlocks(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectExec("INSERT INTO call_retries").WillReturnError(&mysql.MySQLError{Number: 1213})
	mock.ExpectExec("INSERT INTO call_retries").WillReturnError(&mysql.MySQLError{Number: 1062})
	id, err := d.CreateRetry(2, 3, 4, 3, time.Now(), 9)
	require.NoError(t, err)
	require.Zero(t, id, "the other callback already queued the retry")

	unknown := errors.New("database connection lost")
	mock.ExpectExec("INSERT INTO call_retries").WillReturnError(unknown)
	_, err = d.CreateRetry(2, 3, 4, 3, time.Now(), 9)
	require.ErrorIs(t, err, unknown)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRetryClaimRequiresDueUnclaimedAIAndActiveCampaign(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	query := `UPDATE call_retries r SET dispatch_claimed=1.*r.id=\? AND r.org_id=\? AND r.status='pending' AND r.dispatch_claimed=0.*r.next_attempt_at <= NOW\(\).*c.auto_retry_enabled=1 AND c.status='active'.*cl.is_ai_call=1`
	for _, rows := range []int64{1, 0} {
		mock.ExpectExec(query).WithArgs(int64(1), int64(4)).WillReturnResult(sqlmock.NewResult(0, rows))
		claimed, err := d.ClaimRetry(1, 4)
		require.NoError(t, err)
		require.Equal(t, rows == 1, claimed)
	}
	mock.ExpectExec(query).WithArgs(int64(1), int64(4)).WillReturnError(errors.New("database unavailable"))
	claimed, err := d.ClaimRetry(1, 4)
	require.Error(t, err)
	require.False(t, claimed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFinishingRetryDoesNotReopenCompletedOrCancelledChain(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectQuery(`SELECT COALESCE\(attempts,0\).*WHERE id=\?`).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"attempts", "max_attempts"}).AddRow(0, 3))
	mock.ExpectExec(`UPDATE call_retries SET attempts=\?, next_attempt_at=\?, dispatch_claimed=0 WHERE id=\? AND status='pending' AND dispatch_claimed=1`).
		WithArgs(1, sqlmock.AnyArg(), int64(1)).WillReturnResult(sqlmock.NewResult(0, 0))
	exhausted, err := d.IncrRetryAttempt(1)
	require.NoError(t, err)
	require.False(t, exhausted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCallLogOnlyExplicitAIIsEligibleForRetries(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	for _, kind := range [][]bool{nil, {false}, {true}} {
		wantAI := len(kind) == 1 && kind[0]
		mock.ExpectExec(`INSERT INTO call_logs .*is_ai_call`).
			WithArgs(int64(2), int64(3), int64(4), nil, "sid", "tata", "123", "initiated", wantAI).
			WillReturnResult(sqlmock.NewResult(7, 1))
		_, err := d.SaveCallLog(2, 3, 4, 0, "sid", "tata", "123", "initiated", kind...)
		require.NoError(t, err)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
