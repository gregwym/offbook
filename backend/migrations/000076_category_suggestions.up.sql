-- #977: global re-analysis can persist one budgeted summary of suggested
-- existing-category renames, merges and hierarchy moves. Results stay
-- suggestions only; no category row is changed.
ALTER TABLE classification_analysis_jobs
    ADD COLUMN summary_state TEXT NOT NULL DEFAULT ''
        CHECK (summary_state IN ('', 'pending', 'running', 'completed', 'failed')),
    ADD COLUMN summary_result JSONB NULL,
    ADD COLUMN summary_error TEXT NULL;

-- In-flight or retryable global passes started before this migration still
-- need their one summary request; completed legacy passes and ordinary jobs
-- stay untouched.
UPDATE classification_analysis_jobs
SET summary_state = 'pending'
WHERE reanalyze = TRUE
  AND summary_state = ''
  AND state IN ('running', 'paused', 'failed');
