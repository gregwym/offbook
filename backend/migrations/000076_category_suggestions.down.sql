ALTER TABLE classification_analysis_jobs
    DROP COLUMN IF EXISTS summary_error,
    DROP COLUMN IF EXISTS summary_result,
    DROP COLUMN IF EXISTS summary_state;
