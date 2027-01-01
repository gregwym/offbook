ALTER TABLE user_settings
    ADD COLUMN auto_price_refresh BOOLEAN NOT NULL DEFAULT FALSE;
-- Everyone gets the server's choice, also people who never saved a setting.
INSERT INTO user_settings (user_id, auto_price_refresh)
SELECT u.id, TRUE
FROM users u, instance_config c
WHERE c.auto_price_refresh
ON CONFLICT (user_id) DO UPDATE SET auto_price_refresh = TRUE;
ALTER TABLE instance_config
    DROP COLUMN auto_price_refresh;
