-- #954: thinking depth for AI categorization. 'none' keeps the request
-- every model received before this setting existed.
ALTER TABLE user_settings ADD COLUMN reasoning_effort text NOT NULL DEFAULT 'none'
    CHECK (reasoning_effort IN ('none', 'low', 'medium', 'high'));
