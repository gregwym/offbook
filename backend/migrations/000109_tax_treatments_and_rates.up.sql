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

-- Records key rows by their id, but user_settings is keyed by user_id. This
-- trigger notes changes to the settings row under that key so MCP change
-- preview and undo work for the tax rates. Inserts are left out: the settings
-- repository creates a missing row and updates it in one call, and the update
-- already records the values before and after.
CREATE FUNCTION record_change_settings() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    old_row JSONB := CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END;
    new_row JSONB := CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END;
    whole JSONB := coalesce(new_row, old_row);
BEGIN
    IF TG_OP = 'UPDATE' THEN
        SELECT jsonb_object_agg(key, value), jsonb_object_agg(key, whole -> key)
          INTO old_row, new_row
          FROM jsonb_each(old_row)
         WHERE key <> 'updated_at' AND value IS DISTINCT FROM whole -> key;
        IF old_row IS NULL THEN
            RETURN NULL;
        END IF;
    END IF;
    INSERT INTO record_changes (receipt_id, table_name, row_id, owner_id, before, after)
    VALUES (current_setting('offbook.receipt_id')::BIGINT, TG_TABLE_NAME,
            (whole ->> 'user_id')::BIGINT, (whole ->> 'user_id')::BIGINT, old_row, new_row);
    RETURN NULL;
END $$;

CREATE TRIGGER record_change AFTER UPDATE OR DELETE ON user_settings FOR EACH ROW
    WHEN (current_setting('offbook.receipt_id', TRUE) <> '') EXECUTE FUNCTION record_change_settings();
