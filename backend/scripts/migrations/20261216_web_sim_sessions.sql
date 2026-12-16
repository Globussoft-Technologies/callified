-- Durable campaign-only simulator identity and complete post-call results.
-- Also ensured idempotently by the Go backend on startup.
CREATE TABLE IF NOT EXISTS web_sim_sessions (
 stream_sid VARCHAR(128) NOT NULL PRIMARY KEY,
 org_id BIGINT NOT NULL,
 campaign_id BIGINT NOT NULL DEFAULT 0,
 user_id BIGINT NOT NULL,
 client_reference VARCHAR(128) NOT NULL DEFAULT '',
 status VARCHAR(24) NOT NULL DEFAULT 'created',
 result_json LONGTEXT NULL,
 error_message VARCHAR(255) NOT NULL DEFAULT '',
 created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
 updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
 INDEX idx_web_sim_org_campaign (org_id, campaign_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
