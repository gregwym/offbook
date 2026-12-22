ALTER TABLE ai_use_cases DROP CONSTRAINT ai_use_cases_key_check;
ALTER TABLE ai_use_cases ADD CONSTRAINT ai_use_cases_key_check
    CHECK (key IN ('categorization', 'statement_extraction', 'personal_qa', 'household_qa'));
