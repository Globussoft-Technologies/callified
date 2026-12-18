-- Run after 20261215_tata_account_management.sql. Backend startup also ensures
-- this schema and migrates legacy exclusive central assignments transactionally.
CREATE TABLE IF NOT EXISTS tata_account_organizations (
    account_id BIGINT NOT NULL,
    org_id BIGINT NOT NULL,
    assignment_version BIGINT NOT NULL DEFAULT 1,
    active TINYINT(1) NOT NULL DEFAULT 1,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (org_id, account_id),
    INDEX idx_tata_account_active (account_id, active)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

START TRANSACTION;
INSERT IGNORE INTO tata_account_organizations (account_id, org_id, assignment_version, active)
SELECT id, org_id, assignment_version, 1
FROM org_exotel_accounts
WHERE is_central=1 AND org_id>0 AND user_id IS NULL
  AND provider IN ('tata','smartflo','tata_tele')
  AND COALESCE(direction,'outbound')='outbound';
UPDATE org_exotel_accounts SET org_id=0
WHERE is_central=1 AND org_id>0 AND user_id IS NULL
  AND provider IN ('tata','smartflo','tata_tele')
  AND COALESCE(direction,'outbound')='outbound';
COMMIT;
