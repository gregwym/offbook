ALTER TABLE accounts DROP COLUMN tax_treatment;

ALTER TABLE user_settings
    DROP COLUMN short_term_tax_rate,
    DROP COLUMN long_term_tax_rate;
