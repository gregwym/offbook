DROP TABLE saved_reports;

ALTER TABLE user_settings
    DROP COLUMN nav_order_household,
    DROP COLUMN nav_order_personal;
