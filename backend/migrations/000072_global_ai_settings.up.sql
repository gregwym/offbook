-- #960: one administrator-managed AI configuration for the whole instance.
-- Existing user_settings rows stay untouched: they are historical preferences,
-- never an automatic source of shared credentials or consent.
CREATE TABLE ai_connections (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 120),
    protocol    TEXT NOT NULL CHECK (protocol IN ('openai', 'claude', 'ollama')),
    endpoint    TEXT NOT NULL CHECK (length(endpoint) > 0),
    token_enc   BYTEA NULL,
    revision    BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE ai_use_cases (
    key           TEXT PRIMARY KEY CHECK (key IN ('categorization', 'statement_extraction', 'personal_qa', 'household_qa')),
    connection_id BIGINT NULL REFERENCES ai_connections(id) ON DELETE RESTRICT,
    model         TEXT NOT NULL DEFAULT '',
    effort        TEXT NULL CHECK (effort IS NULL OR effort IN ('none', 'low', 'medium', 'high')),
    active_since  TIMESTAMPTZ NULL,
    -- Categorization only: 'instance' is an administrator's explicit
    -- instance-wide enable (new transactions from active_since onward);
    -- 'legacy' is the explicit adoption of one personal connection, where
    -- each member keeps their own verified historical permission and start.
    categorization_license TEXT NOT NULL DEFAULT 'instance'
        CHECK (categorization_license IN ('instance', 'legacy')),
    revision      BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX ai_use_cases_connection_idx ON ai_use_cases (connection_id);

-- Statement extraction is a resumable ingestion job. The request returns a
-- job immediately; progress and previews are read back, and only an explicit
-- commit writes ledger/account changes. dispatch_state separates a request
-- that never left this process from one whose provider may have charged.
ALTER TABLE ingestion_jobs
    ADD COLUMN error_code TEXT NULL,
    ADD COLUMN dispatch_state TEXT NOT NULL DEFAULT 'not_sent'
        CHECK (dispatch_state IN ('not_sent', 'may_have_sent', 'received')),
    ADD COLUMN statement_meta JSONB NULL,
    ADD COLUMN discarded_at TIMESTAMPTZ NULL,
    ADD COLUMN target_config_version TEXT NULL,
    ADD COLUMN target_connection_id BIGINT NULL REFERENCES ai_connections(id) ON DELETE SET NULL;

UPDATE ingestion_jobs
SET dispatch_state = CASE
    WHEN extractor = 'ai' AND status IN ('extracted', 'completed') THEN 'received'
    WHEN extractor = 'ai' AND status = 'processing' THEN 'may_have_sent'
    ELSE 'not_sent'
END;

CREATE INDEX ingestion_jobs_active_account_idx
    ON ingestion_jobs (user_id, account_id, status)
    WHERE status IN ('processing', 'extracted');

-- Older releases allowed several unconfirmed previews for the same file.
-- Keep the newest one usable and retire the others as non-preview failures;
-- committed rows and their undo links are never touched.
WITH ranked AS (
    SELECT id,
           ROW_NUMBER() OVER (
               PARTITION BY user_id, account_id, content_hash
               ORDER BY created_at DESC, id DESC
           ) AS rn
    FROM ingestion_jobs
    WHERE status IN ('processing', 'extracted')
      AND content_hash IS NOT NULL
      AND discarded_at IS NULL
)
UPDATE ingestion_jobs AS j
SET status = 'failed',
    error_code = 'superseded',
    error_message = 'An older unconfirmed preview of this file was replaced during upgrade. Nothing was posted to the ledger.',
    extraction = NULL,
    statement_meta = NULL,
    updated_at = NOW()
FROM ranked AS r
WHERE j.id = r.id AND r.rn > 1;

CREATE UNIQUE INDEX ingestion_jobs_one_active_hash_idx
    ON ingestion_jobs (user_id, account_id, content_hash)
    WHERE status IN ('processing', 'extracted') AND content_hash IS NOT NULL AND discarded_at IS NULL;
