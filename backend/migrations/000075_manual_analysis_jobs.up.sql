-- #977: manual Organize analysis runs as a server-side background job.
-- Jobs reuse the persisted classification work queue (kind = 'manual') and
-- the UTC-day classification_budget_days counter so closing the page, a
-- restart, or a budget window resume from storage instead of an in-memory
-- goroutine.
CREATE TABLE classification_analysis_jobs (
    id                    BIGSERIAL PRIMARY KEY,
    user_id               BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    state                 TEXT NOT NULL DEFAULT 'running'
        CHECK (state IN ('running', 'paused', 'completed', 'failed')),
    reanalyze             BOOLEAN NOT NULL DEFAULT FALSE,
    since                 TIMESTAMPTZ NULL,
    classification_prompt TEXT NOT NULL DEFAULT '',
    analysis_key          TEXT NOT NULL,
    total_tasks           INTEGER NOT NULL DEFAULT 0 CHECK (total_tasks >= 0),
    completed_tasks       INTEGER NOT NULL DEFAULT 0 CHECK (completed_tasks >= 0),
    remaining_tasks       INTEGER NOT NULL DEFAULT 0 CHECK (remaining_tasks >= 0),
    failed_tasks          INTEGER NOT NULL DEFAULT 0 CHECK (failed_tasks >= 0),
    batches               INTEGER NOT NULL DEFAULT 0 CHECK (batches >= 0),
    last_error            TEXT NULL,
    locked_until          TIMESTAMPTZ NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at           TIMESTAMPTZ NULL
);

CREATE UNIQUE INDEX classification_analysis_jobs_active_user_idx
    ON classification_analysis_jobs (user_id)
    WHERE state IN ('running', 'paused');

CREATE INDEX classification_analysis_jobs_due_idx
    ON classification_analysis_jobs (state, locked_until, updated_at, id);

ALTER TABLE classification_work_items
    ADD COLUMN kind TEXT NOT NULL DEFAULT 'auto'
        CHECK (kind IN ('auto', 'manual')),
    ADD COLUMN job_id BIGINT NULL REFERENCES classification_analysis_jobs(id) ON DELETE CASCADE,
    ADD COLUMN task_id TEXT NULL;

ALTER TABLE classification_work_items
    DROP CONSTRAINT classification_work_items_user_id_transaction_id_key;

ALTER TABLE classification_work_items
    ADD CONSTRAINT classification_work_items_manual_shape CHECK (
        (kind = 'auto' AND job_id IS NULL AND task_id IS NULL)
        OR (kind = 'manual' AND job_id IS NOT NULL AND task_id IS NOT NULL AND task_id <> '')
    );

CREATE UNIQUE INDEX classification_work_items_auto_unique
    ON classification_work_items (user_id, transaction_id)
    WHERE kind = 'auto';

CREATE UNIQUE INDEX classification_work_items_manual_unique
    ON classification_work_items (job_id, task_id)
    WHERE kind = 'manual';

CREATE INDEX classification_work_items_manual_job_idx
    ON classification_work_items (job_id, state, id)
    WHERE kind = 'manual';
