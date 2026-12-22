-- AI settings have one source: ai_connections and ai_use_cases. Drop the
-- pre-#960 personal settings, the bookkeeping that carried them over, and the
-- per-row revisions (the last save by an administrator wins).
UPDATE ai_use_cases
SET active_since = COALESCE(
    active_since,
    (SELECT MIN(categorize_since) FROM user_settings WHERE auto_categorize),
    NOW())
WHERE key = 'categorization' AND connection_id IS NOT NULL;

ALTER TABLE ai_use_cases
    DROP COLUMN categorization_license,
    DROP COLUMN revision;
ALTER TABLE ai_connections DROP COLUMN revision;

ALTER TABLE user_settings
    DROP COLUMN preferred_provider,
    DROP COLUMN api_endpoint,
    DROP COLUMN api_token_enc,
    DROP COLUMN preferred_model,
    DROP COLUMN auto_categorize,
    DROP COLUMN categorize_since,
    DROP COLUMN reasoning_effort;

DROP TABLE classification_legacy_handoffs;
