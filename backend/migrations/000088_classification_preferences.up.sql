-- What the owner tells the model about categories is a lasting preference that
-- automatic classification follows too, not an edited prompt for one run.
ALTER TABLE user_settings ADD COLUMN classification_preferences TEXT NOT NULL DEFAULT '';
ALTER TABLE classification_runs DROP COLUMN prompt;
