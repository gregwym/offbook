ALTER TABLE classification_work_items
    DROP CONSTRAINT IF EXISTS classification_work_items_manual_shape;

DROP INDEX IF EXISTS classification_analysis_jobs_due_idx;
DROP INDEX IF EXISTS classification_analysis_jobs_active_user_idx;
DROP INDEX IF EXISTS classification_work_items_manual_job_idx;
DROP INDEX IF EXISTS classification_work_items_manual_unique;
DROP INDEX IF EXISTS classification_work_items_auto_unique;

DELETE FROM classification_work_items WHERE kind = 'manual';

ALTER TABLE classification_work_items
    DROP CONSTRAINT IF EXISTS classification_work_items_job_id_fkey;

ALTER TABLE classification_work_items
    DROP COLUMN IF EXISTS task_id,
    DROP COLUMN IF EXISTS job_id,
    DROP COLUMN IF EXISTS kind;

ALTER TABLE classification_work_items
    ADD CONSTRAINT classification_work_items_user_id_transaction_id_key UNIQUE (user_id, transaction_id);

DROP TABLE IF EXISTS classification_analysis_jobs;
