package db

import "time"

// Retry mirrors the call_retries table.
type Retry struct {
	ID            int64  `json:"id"`
	LeadID        int64  `json:"lead_id"`
	CampaignID    int64  `json:"campaign_id"`
	OrgID         int64  `json:"org_id"`
	Attempts      int    `json:"attempts"`
	MaxAttempts   int    `json:"max_attempts"`
	Status        string `json:"status"` // pending, completed, exhausted, cancelled
	NextAttemptAt string `json:"next_attempt_at"`
	CreatedAt     string `json:"created_at"`
}

// CampaignAutoRetriesEnabled fails closed for missing campaigns and wrong orgs.
func (d *DB) CampaignAutoRetriesEnabled(orgID, campaignID int64) (bool, error) {
	var enabled bool
	err := d.pool.QueryRow(`SELECT EXISTS(SELECT 1 FROM campaigns WHERE id=? AND org_id=? AND auto_retry_enabled=1 AND status='active')`, campaignID, orgID).Scan(&enabled)
	return enabled, err
}

// CreateRetry enqueues a confirmed AI call. A repeated callback or a lead
// with an existing active chain returns zero, as do ineligible campaigns.
func (d *DB) CreateRetry(leadID, campaignID, orgID int64, maxAttempts int, nextAttempt time.Time, sourceCallLogID ...int64) (int64, error) {
	if len(sourceCallLogID) != 1 || sourceCallLogID[0] <= 0 {
		return 0, nil
	}
	const insert = `
		INSERT INTO call_retries (lead_id, campaign_id, org_id, attempts, max_attempts, status, next_attempt_at, source_call_log_id)
		SELECT ?,?,?,0,?,'pending',?,? FROM campaigns WHERE id=? AND org_id=? AND auto_retry_enabled=1 AND status='active'
		AND EXISTS (SELECT 1 FROM call_logs cl WHERE cl.id=? AND cl.org_id=? AND cl.campaign_id=? AND cl.lead_id=? AND cl.is_ai_call=1)`
	const maxAttemptsToInsert = 4
	for attempt := 1; ; attempt++ {
		res, err := d.pool.Exec(insert, leadID, nullInt64(campaignID), orgID, maxAttempts, nextAttempt, sourceCallLogID[0],
			campaignID, orgID, sourceCallLogID[0], orgID, campaignID, leadID)
		switch {
		case err == nil:
			return res.LastInsertId()
		case isMySQLError(err, 1062):
			return 0, nil
		case isMySQLError(err, 1213) && attempt < maxAttemptsToInsert:
			// InnoDB rolled back this insert; retrying it cannot dispatch a call.
			time.Sleep(time.Duration(attempt) * 5 * time.Millisecond)
		default:
			return 0, err
		}
	}
}

// GetPendingRetries returns retries that are due and still pending.
func (d *DB) GetPendingRetries() ([]Retry, error) {
	rows, err := d.pool.Query(`
		SELECT id, lead_id, COALESCE(campaign_id,0), org_id,
		COALESCE(attempts,0), COALESCE(max_attempts,3),
		COALESCE(status,'pending'),
		DATE_FORMAT(next_attempt_at,'%Y-%m-%d %H:%i:%s'),
		DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_retries
		WHERE status='pending' AND dispatch_claimed=0 AND next_attempt_at <= NOW()
 AND EXISTS (SELECT 1 FROM call_logs cl WHERE cl.id=call_retries.source_call_log_id AND cl.org_id=call_retries.org_id AND cl.campaign_id=call_retries.campaign_id AND cl.lead_id=call_retries.lead_id AND cl.is_ai_call=1)
		AND EXISTS (SELECT 1 FROM campaigns c WHERE c.id=call_retries.campaign_id AND c.org_id=call_retries.org_id AND c.auto_retry_enabled=1 AND c.status='active')
		ORDER BY next_attempt_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRetries(rows)
}

// GetRetriesByCampaign returns all retries for a campaign.
func (d *DB) GetRetriesByCampaign(campaignID int64) ([]Retry, error) {
	rows, err := d.pool.Query(`
		SELECT id, lead_id, COALESCE(campaign_id,0), org_id,
		COALESCE(attempts,0), COALESCE(max_attempts,3),
		COALESCE(status,'pending'),
		DATE_FORMAT(next_attempt_at,'%Y-%m-%d %H:%i:%s'),
		DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_retries WHERE campaign_id=? ORDER BY id DESC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRetries(rows)
}

// RetryWithLead enriches a Retry row with the lead's name and phone (joined
// from leads) and exposes the row using the field names the Retries tab
// renders — `attempt`, `retry_time`, `first_name`, `last_name`, `phone`.
// Issue #77 — the tab fell back to "no retries" forever because there was
// no enriched read endpoint at all (route was unregistered → 404).
type RetryWithLead struct {
	ID          int64  `json:"id"`
	LeadID      int64  `json:"lead_id"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Phone       string `json:"phone"`
	CampaignID  int64  `json:"campaign_id"`
	OrgID       int64  `json:"org_id"`
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"max_attempts"`
	Status      string `json:"status"`
	RetryTime   string `json:"retry_time"`
	CreatedAt   string `json:"created_at"`
}

// GetRetriesByCampaignWithLead returns retries joined to leads so the UI can
// render Lead Name + Phone without a second fetch. Drops the org filter
// implicit (campaign_id alone scopes it because campaigns are org-scoped).
func (d *DB) GetRetriesByCampaignWithLead(campaignID int64, execIDs []int64, applyExecFilter bool) ([]RetryWithLead, error) {
	return d.GetRetriesByCampaignWithLeadFiltered(campaignID, execIDs, applyExecFilter, CampaignActivityFilter{})
}

// GetRetriesByCampaignWithLeadFiltered applies search to lead details and the
// date range to the retry time displayed by the dashboard.
func (d *DB) GetRetriesByCampaignWithLeadFiltered(campaignID int64, execIDs []int64, applyExecFilter bool, filter CampaignActivityFilter) ([]RetryWithLead, error) {
	q := `
		SELECT r.id, r.lead_id,
		       COALESCE(l.first_name,''), COALESCE(l.last_name,''), COALESCE(l.phone,''),
		       COALESCE(r.campaign_id,0), COALESCE(r.org_id,0),
		       COALESCE(r.attempts,0), COALESCE(r.max_attempts,3),
		       COALESCE(r.status,'pending'),
		       DATE_FORMAT(r.next_attempt_at,'%Y-%m-%d %H:%i:%s'),
		       DATE_FORMAT(r.created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_retries r
		LEFT JOIN leads l ON l.id = r.lead_id
		WHERE r.campaign_id=?`
	args := []any{campaignID}
	if c, a := execFilterClause(execIDs, applyExecFilter); c != "" {
		q += ` AND ` + c
		args = append(args, a...)
	}
	if c, a := campaignActivityFilterClause(filter, "r.next_attempt_at"); c != "" {
		q += ` AND ` + c
		args = append(args, a...)
	}
	q += ` ORDER BY r.id DESC`
	rows, err := d.pool.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []RetryWithLead
	for rows.Next() {
		var v RetryWithLead
		if err := rows.Scan(&v.ID, &v.LeadID, &v.FirstName, &v.LastName, &v.Phone,
			&v.CampaignID, &v.OrgID, &v.Attempt, &v.MaxAttempts, &v.Status,
			&v.RetryTime, &v.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, v)
	}
	return list, rows.Err()
}

// UpdateRetryStatus updates status for a retry (completed/exhausted/cancelled).
func (d *DB) UpdateRetryStatus(id int64, status string) error {
	_, err := d.pool.Exec(
		`UPDATE call_retries SET status=? WHERE id=?`, status, id)
	return err
}

// CompleteActiveRetry closes the active retry chain for a lead once the
// provider confirms a successful final call result.
func (d *DB) CompleteActiveRetry(leadID, campaignID int64) error {
	_, err := d.pool.Exec(`
		UPDATE call_retries
		SET status='completed'
		WHERE lead_id=? AND campaign_id=? AND status IN ('pending','exhausted')`,
		leadID, nullInt64(campaignID))
	return err
}

// IncrRetryAttempt increments attempts and schedules the next retry with exponential backoff.
// Returns true if exhausted (attempts >= max_attempts).
func (d *DB) IncrRetryAttempt(id int64) (exhausted bool, err error) {
	// Fetch current state
	var attempts, maxAttempts int
	if err = d.pool.QueryRow(
		`SELECT COALESCE(attempts,0), COALESCE(max_attempts,3) FROM call_retries WHERE id=?`, id,
	).Scan(&attempts, &maxAttempts); err != nil {
		return false, err
	}
	attempts++
	if attempts >= maxAttempts {
		_, err = d.pool.Exec(
			`UPDATE call_retries SET attempts=?, status='exhausted', dispatch_claimed=0 WHERE id=? AND status='pending' AND dispatch_claimed=1`, attempts, id)
		return true, err
	}
	// Exponential backoff: 30m, 1h, 2h, ...
	backoff := time.Duration(30<<uint(attempts-1)) * time.Minute
	next := time.Now().Add(backoff)
	_, err = d.pool.Exec(
		`UPDATE call_retries SET attempts=?, next_attempt_at=?, dispatch_claimed=0 WHERE id=? AND status='pending' AND dispatch_claimed=1`,
		attempts, next, id)
	return false, err
}

func scanRetries(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]Retry, error) {
	var list []Retry
	for rows.Next() {
		var r Retry
		if err := rows.Scan(&r.ID, &r.LeadID, &r.CampaignID, &r.OrgID,
			&r.Attempts, &r.MaxAttempts, &r.Status,
			&r.NextAttemptAt, &r.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// ClaimRetry atomically admits only one worker, and rechecks eligibility at dispatch.
// Claims are deliberately not automatically expired: after a crash the provider may
// already have accepted a call. Replaying such an ambiguous attempt could duplicate it.
func (d *DB) ClaimRetry(id, orgID int64) (bool, error) {
	res, err := d.pool.Exec(`UPDATE call_retries r SET dispatch_claimed=1
 WHERE r.id=? AND r.org_id=? AND r.status='pending' AND r.dispatch_claimed=0
 AND r.next_attempt_at <= NOW() AND COALESCE(r.attempts,0)<COALESCE(r.max_attempts,3)
 AND EXISTS (SELECT 1 FROM campaigns c WHERE c.id=r.campaign_id AND c.org_id=r.org_id AND c.auto_retry_enabled=1 AND c.status='active')
 AND EXISTS (SELECT 1 FROM call_logs cl WHERE cl.id=r.source_call_log_id AND cl.org_id=r.org_id AND cl.campaign_id=r.campaign_id AND cl.lead_id=r.lead_id AND cl.is_ai_call=1)`, id, orgID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ReleaseRetryClaim is only safe when no provider call was placed (e.g. no credits).
func (d *DB) ReleaseRetryClaim(id, orgID int64) error {
	_, err := d.pool.Exec(`UPDATE call_retries SET dispatch_claimed=0 WHERE id=? AND org_id=? AND status='pending' AND dispatch_claimed=1`, id, orgID)
	return err
}
