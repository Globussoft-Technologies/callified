CREATE TABLE IF NOT EXISTS organization_retirements (
    org_id BIGINT PRIMARY KEY,
    requested_by BIGINT NOT NULL,
    requested_at DATETIME NOT NULL,
    reason VARCHAR(500) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS admin_subscription_owners (
    subscription_id BIGINT PRIMARY KEY,
    owner_org_id BIGINT NOT NULL,
    owner_user_id BIGINT NOT NULL UNIQUE,
    billing_contact_email VARCHAR(255) NOT NULL,
    INDEX idx_subscription_owner_org (owner_org_id, owner_user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
