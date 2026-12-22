-- ADR 0042: one AI access key, and one generic record of every change made
-- through it. Report-only and troubleshooting keys stop working; the key that
-- can already change records keeps working.
ALTER TABLE users
    DROP CONSTRAINT mcp_household_requires_key,
    DROP COLUMN mcp_household_id,
    DROP COLUMN mcp_key_hash,
    DROP COLUMN mcp_debug_key_hash;
ALTER TABLE users RENAME COLUMN mcp_unified_key_hash TO mcp_key_hash;
ALTER TABLE users RENAME CONSTRAINT users_mcp_unified_key_hash_key TO users_mcp_key_hash_key;

-- An opening the owner set by hand is acknowledged, so sync leaves it alone
-- without looking through past corrections.
UPDATE transactions t SET acknowledged_at = now()
 WHERE t.kind = 'opening_balance' AND t.acknowledged_at IS NULL AND t.deleted_at IS NULL
   AND EXISTS (
       SELECT FROM correction_receipts r, jsonb_array_elements(r.changes) c
        WHERE r.user_id = t.user_id AND c->>'action' = 'opening'
          AND c->>'transaction_id' = t.id::text);

-- Receipts from before this migration keep what they said in legacy_changes.
ALTER TABLE correction_receipts RENAME TO change_receipts;
ALTER TABLE change_receipts RENAME COLUMN changes TO legacy_changes;
ALTER TABLE change_receipts ALTER COLUMN legacy_changes DROP NOT NULL;

CREATE TABLE record_changes (
    id BIGSERIAL PRIMARY KEY,
    receipt_id BIGINT NOT NULL REFERENCES change_receipts (id) ON DELETE CASCADE,
    table_name TEXT NOT NULL,
    row_id BIGINT NOT NULL,
    owner_id BIGINT,
    -- The whole row for an insert or delete, only the changed columns for an
    -- update. NULL means the row did not exist.
    before JSONB,
    after JSONB,
    CHECK (before IS NOT NULL OR after IS NOT NULL)
);
CREATE INDEX idx_record_changes_receipt ON record_changes (receipt_id, id);

-- Writes one row per change while a receipt is open (SET LOCAL
-- offbook.receipt_id). Ordinary app and sync writes never open one.
CREATE FUNCTION record_change() RETURNS TRIGGER LANGUAGE plpgsql AS $$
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
            (whole ->> 'id')::BIGINT, (whole ->> 'user_id')::BIGINT, old_row, new_row);
    RETURN NULL;
END $$;

DO $$
DECLARE
    name TEXT;
BEGIN
    FOREACH name IN ARRAY ARRAY[
        'accounts', 'transactions', 'transaction_splits', 'account_balance_observations',
        'categories', 'categorization_rules', 'budgets', 'budget_amounts',
        'savings_goals', 'savings_goal_contributions', 'prices', 'positions'] LOOP
        EXECUTE format(
            'CREATE TRIGGER record_change AFTER INSERT OR UPDATE OR DELETE ON %I FOR EACH ROW '
            'WHEN (current_setting(''offbook.receipt_id'', TRUE) <> '''') EXECUTE FUNCTION record_change()', name);
    END LOOP;
END $$;
