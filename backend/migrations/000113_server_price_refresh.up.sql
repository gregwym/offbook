-- ADR 0014 §3: prices are shared by everyone on the server, so updating them
-- every day is one setting for the server. It starts as
-- the administrator had it.
ALTER TABLE instance_config
    ADD COLUMN auto_price_refresh BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE instance_config
SET auto_price_refresh = EXISTS (
    SELECT 1 FROM user_settings s JOIN users u ON u.id = s.user_id
    WHERE u.is_admin AND s.auto_price_refresh
);
ALTER TABLE user_settings
    DROP COLUMN auto_price_refresh;
