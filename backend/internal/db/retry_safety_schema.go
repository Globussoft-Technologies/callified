package db

import "fmt"

const callRetriesSchema = `CREATE TABLE IF NOT EXISTS call_retries (
	id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
	lead_id BIGINT NOT NULL,
	campaign_id BIGINT DEFAULT NULL,
	org_id BIGINT NOT NULL,
	attempts INT NOT NULL DEFAULT 0,
	max_attempts INT NOT NULL DEFAULT 3,
	status VARCHAR(16) NOT NULL DEFAULT 'pending',
	next_attempt_at DATETIME NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	source_call_log_id BIGINT DEFAULT NULL,
	dispatch_claimed TINYINT(1) NOT NULL DEFAULT 0,
	active_ai_chain TINYINT GENERATED ALWAYS AS
		(CASE WHEN source_call_log_id IS NOT NULL AND status IN ('pending','exhausted') THEN 1 ELSE NULL END) STORED,
	UNIQUE KEY uq_call_retries_source (source_call_log_id),
	UNIQUE KEY uq_call_retries_active_ai_chain (org_id, campaign_id, lead_id, active_ai_chain),
	KEY idx_call_retries_due (status, dispatch_claimed, next_attempt_at),
	KEY idx_call_retries_campaign (campaign_id, id)
) ENGINE=InnoDB`

// EnsureRetrySafetyColumns keeps existing, unclassified call attempts fail-closed.
func (d *DB) EnsureRetrySafetyColumns() error {
	if _, err := d.pool.Exec(callRetriesSchema); err != nil {
		return fmt.Errorf("ensure call retries table: %w", err)
	}
	for _, q := range []string{
		`ALTER TABLE call_logs ADD COLUMN is_ai_call TINYINT(1) NOT NULL DEFAULT 0`,
		`ALTER TABLE call_retries ADD COLUMN source_call_log_id BIGINT DEFAULT NULL`,
		`ALTER TABLE call_retries ADD COLUMN dispatch_claimed TINYINT(1) NOT NULL DEFAULT 0`,
		`ALTER TABLE call_retries ADD COLUMN active_ai_chain TINYINT GENERATED ALWAYS AS
			(CASE WHEN source_call_log_id IS NOT NULL AND status IN ('pending','exhausted') THEN 1 ELSE NULL END) STORED`,
	} {
		if _, err := d.pool.Exec(q); err != nil && !isMySQLError(err, 1060) {
			return fmt.Errorf("retry safety schema: %w", err)
		}
	}
	// Python-era schemas require retry_after even after next_attempt_at was
	// backfilled. Let Go omit the old column without changing historical rows.
	var requiresRetryAfter bool
	if err := d.pool.QueryRow(`SELECT EXISTS (SELECT 1 FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='call_retries'
		AND COLUMN_NAME='retry_after' AND IS_NULLABLE='NO')`).Scan(&requiresRetryAfter); err != nil {
		return fmt.Errorf("inspect legacy retry schedule: %w", err)
	}
	if requiresRetryAfter {
		if _, err := d.pool.Exec(`ALTER TABLE call_retries MODIFY COLUMN retry_after DATETIME NULL DEFAULT NULL`); err != nil {
			return fmt.Errorf("allow Go retry scheduling on legacy schema: %w", err)
		}
	}
	for _, q := range []string{
		`ALTER TABLE call_retries ADD UNIQUE KEY uq_call_retries_source (source_call_log_id)`,
		`ALTER TABLE call_retries ADD UNIQUE KEY uq_call_retries_active_ai_chain (org_id, campaign_id, lead_id, active_ai_chain)`,
	} {
		if _, err := d.pool.Exec(q); err != nil && !isMySQLError(err, 1061) {
			return fmt.Errorf("retry safety index: %w", err)
		}
	}
	return nil
}
