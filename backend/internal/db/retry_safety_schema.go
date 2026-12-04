package db

import "fmt"

// EnsureRetrySafetyColumns keeps existing, unclassified call attempts fail-closed.
func (d *DB) EnsureRetrySafetyColumns() error {
	for _, q := range []string{
		`ALTER TABLE call_logs ADD COLUMN is_ai_call TINYINT(1) NOT NULL DEFAULT 0`,
		`ALTER TABLE call_retries ADD COLUMN source_call_log_id BIGINT DEFAULT NULL`,
		`ALTER TABLE call_retries ADD COLUMN dispatch_claimed TINYINT(1) NOT NULL DEFAULT 0`,
	} {
		if _, err := d.pool.Exec(q); err != nil && !isMySQLError(err, 1060) {
			return fmt.Errorf("retry safety schema: %w", err)
		}
	}
	return nil
}
