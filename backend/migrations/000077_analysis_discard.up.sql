-- #977: a manual Organize analysis round can be discarded without touching
-- applied ledger decisions, undo history or automatic classification work.
-- New rounds own their cached verdicts in a round-scoped table so abandoning
-- one round never deletes an independent or legacy result.
ALTER TABLE classification_analysis_jobs
    ADD COLUMN discarded_at TIMESTAMPTZ NULL,
    ADD COLUMN discard_note TEXT NULL,
    ADD COLUMN round_tracked BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE classification_analysis_jobs
    DROP CONSTRAINT IF EXISTS classification_analysis_jobs_state_check;
ALTER TABLE classification_analysis_jobs
    ADD CONSTRAINT classification_analysis_jobs_state_check
        CHECK (state IN ('running', 'paused', 'completed', 'failed', 'discarded'));

CREATE TABLE classification_analysis_verdicts (
    id          BIGSERIAL PRIMARY KEY,
    job_id      BIGINT NOT NULL REFERENCES classification_analysis_jobs(id) ON DELETE CASCADE,
    user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    merchant_key TEXT NOT NULL,
    pattern     JSONB NOT NULL,
    category_id BIGINT NULL REFERENCES categories(id) ON DELETE SET NULL,
    confidence  NUMERIC(5, 4) NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    provider    TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT classification_analysis_verdicts_job_key UNIQUE (job_id, merchant_key)
);

CREATE INDEX classification_analysis_verdicts_user_key_idx
    ON classification_analysis_verdicts (user_id, merchant_key, updated_at DESC, id DESC);
