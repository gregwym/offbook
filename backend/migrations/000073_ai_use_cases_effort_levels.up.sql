-- #970: allow model-supported protocol effort levels and unambiguous Ollama
-- boolean/named choices in the global use-case table. Existing values,
-- nullable text storage, user_settings and every other table stay unchanged.
ALTER TABLE ai_use_cases DROP CONSTRAINT IF EXISTS ai_use_cases_effort_check;
ALTER TABLE ai_use_cases
    ADD CONSTRAINT ai_use_cases_effort_check
    CHECK (effort IS NULL OR length(effort) BETWEEN 1 AND 80);
