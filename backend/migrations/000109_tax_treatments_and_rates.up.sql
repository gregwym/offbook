-- After-tax net worth (#1261): two optional tax rates on a person's settings
-- and one optional tax treatment on an account. All three columns are nullable
-- and roll back by dropping them.
ALTER TABLE user_settings
    ADD COLUMN long_term_tax_rate NUMERIC(9, 4) NULL
        CHECK (long_term_tax_rate IS NULL OR (long_term_tax_rate >= 0 AND long_term_tax_rate <= 100)),
    ADD COLUMN short_term_tax_rate NUMERIC(9, 4) NULL
        CHECK (short_term_tax_rate IS NULL OR (short_term_tax_rate >= 0 AND short_term_tax_rate <= 100));

ALTER TABLE accounts
    ADD COLUMN tax_treatment TEXT NULL
        CHECK (tax_treatment IS NULL OR tax_treatment IN ('taxable', 'taxed_on_withdrawal', 'tax_free'));
