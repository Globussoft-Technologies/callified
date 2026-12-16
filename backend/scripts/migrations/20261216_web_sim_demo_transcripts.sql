-- Demo-only storage. Never include this table in production campaign reports.
CREATE TABLE IF NOT EXISTS web_sim_transcripts (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 org_id BIGINT NOT NULL,
 stream_sid VARCHAR(128) NOT NULL,
 campaign_id BIGINT NOT NULL DEFAULT 0,
 transcript LONGTEXT NOT NULL,
 recording_url TEXT NULL,
 tts_language VARCHAR(16) NOT NULL DEFAULT '',
 duration_s FLOAT NOT NULL DEFAULT 0,
 created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
 UNIQUE KEY uq_web_sim_transcript (org_id,stream_sid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
