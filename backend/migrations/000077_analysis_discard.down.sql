DROP INDEX IF EXISTS classification_analysis_verdicts_user_key_idx;
DROP TABLE IF EXISTS classification_analysis_verdicts;

-- The previous version cannot represent discarded jobs, so remove only those
-- terminal rows before restoring its state constraint. Other job history stays.
DELETE FROM classification_analysis_jobs WHERE state = 'discarded';

ALTER TABLE classification_analysis_jobs
    DROP COLUMN IF EXISTS round_tracked,
    DROP COLUMN IF EXISTS discard_note,
    DROP COLUMN IF EXISTS discarded_at;

ALTER TABLE classification_analysis_jobs
    DROP CONSTRAINT IF EXISTS classification_analysis_jobs_state_check;
ALTER TABLE classification_analysis_jobs
    ADD CONSTRAINT classification_analysis_jobs_state_check
        CHECK (state IN ('running', 'paused', 'completed', 'failed'));
