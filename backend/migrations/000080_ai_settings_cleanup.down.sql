-- Restores the shape only: the dropped personal AI settings are not recovered.
CREATE TABLE classification_legacy_handoffs (
    user_id      BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE user_settings
    ADD COLUMN preferred_provider TEXT NOT NULL DEFAULT 'claude'
        CONSTRAINT user_settings_preferred_provider_check
        CHECK (preferred_provider IN ('claude', 'ollama', 'openai')),
    ADD COLUMN preferred_model TEXT NULL,
    ADD COLUMN api_endpoint TEXT,
    ADD COLUMN api_token_enc BYTEA,
    ADD COLUMN auto_categorize BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN categorize_since TIMESTAMPTZ,
    ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT 'none'
        CHECK (reasoning_effort IN ('none', 'low', 'medium', 'high'));

ALTER TABLE ai_connections
    ADD COLUMN revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0);
ALTER TABLE ai_use_cases
    ADD COLUMN categorization_license TEXT NOT NULL DEFAULT 'instance'
        CHECK (categorization_license IN ('instance', 'legacy')),
    ADD COLUMN revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0);
