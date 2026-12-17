-- Refuse a lossy downgrade: never clear or rewrite saved depth choices.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM ai_use_cases
        WHERE effort IS NOT NULL AND effort NOT IN ('none', 'low', 'medium', 'high')
    ) THEN
        RAISE EXCEPTION 'cannot downgrade migration 73: ai_use_cases.effort contains levels newer than the legacy constraint; adjust them explicitly; no values were changed';
    END IF;
END $$;

ALTER TABLE ai_use_cases DROP CONSTRAINT IF EXISTS ai_use_cases_effort_check;
ALTER TABLE ai_use_cases
    ADD CONSTRAINT ai_use_cases_effort_check
    CHECK (effort IS NULL OR effort IN ('none', 'low', 'medium', 'high'));
