-- Also ensured by backend startup. Existing accounts remain tenant-owned;
-- Tata outgoing configuration access must be explicitly granted by Superadmin.
ALTER TABLE org_exotel_accounts ADD COLUMN is_central TINYINT(1) NOT NULL DEFAULT 0;
ALTER TABLE org_exotel_accounts ADD COLUMN assignment_version BIGINT NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS tata_account_managers (
    user_id BIGINT NOT NULL PRIMARY KEY,
    org_id BIGINT NOT NULL,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_tata_manager_org (org_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
