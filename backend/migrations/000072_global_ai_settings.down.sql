DROP INDEX IF EXISTS ingestion_jobs_one_active_hash_idx;
DROP INDEX IF EXISTS ingestion_jobs_active_account_idx;

ALTER TABLE ingestion_jobs
    DROP COLUMN IF EXISTS target_connection_id,
    DROP COLUMN IF EXISTS target_config_version,
    DROP COLUMN IF EXISTS discarded_at,
    DROP COLUMN IF EXISTS statement_meta,
    DROP COLUMN IF EXISTS dispatch_state,
    DROP COLUMN IF EXISTS error_code;

DROP TABLE IF EXISTS ai_use_cases;
DROP TABLE IF EXISTS ai_connections;
