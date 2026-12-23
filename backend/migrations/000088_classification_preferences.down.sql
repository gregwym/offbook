ALTER TABLE classification_runs ADD COLUMN prompt TEXT NOT NULL DEFAULT '';
ALTER TABLE user_settings DROP COLUMN classification_preferences;
