-- Apply once before deploying the retry worker. Startup also ensures these columns.
-- Do not backfill AI provenance: historical calls/retries have unknown call type.
ALTER TABLE call_logs ADD COLUMN is_ai_call TINYINT(1) NOT NULL DEFAULT 0;
ALTER TABLE call_retries ADD COLUMN source_call_log_id BIGINT DEFAULT NULL;
ALTER TABLE call_retries ADD COLUMN dispatch_claimed TINYINT(1) NOT NULL DEFAULT 0;
-- Claims surviving a process crash need manual investigation of provider call logs.
-- Do not automatically reset them: a provider may already have accepted the call.
