-- The assistant is gone (ADR 0005). Its two use cases had no effect left.
-- Saved conversations stay readable.
DELETE FROM ai_use_cases WHERE key IN ('personal_qa', 'household_qa');
ALTER TABLE ai_use_cases DROP CONSTRAINT ai_use_cases_key_check;
ALTER TABLE ai_use_cases ADD CONSTRAINT ai_use_cases_key_check
    CHECK (key IN ('categorization', 'statement_extraction'));
