-- ADR 0050: a bulk edit, a rules run and Organize are receipts like an
-- assistant's edit list, and one undo takes back any of them.
ALTER TABLE change_receipts ADD COLUMN origin TEXT NOT NULL DEFAULT 'assistant'
    CHECK (origin IN ('assistant', 'bulk_edit', 'rules', 'organize', 'auto'));
ALTER TABLE change_receipts ALTER COLUMN origin DROP DEFAULT;

-- Where the entries of a deleted category went, so that undoing an earlier
-- change does not put them back in the deleted one.
ALTER TABLE categories ADD COLUMN replaced_by BIGINT REFERENCES categories (id);

-- "Which entries did an automatic run change" looks up rows, not receipts.
CREATE INDEX idx_record_changes_row ON record_changes (table_name, row_id);

-- Times inside the rows read the same as when a receipt notes them.
SELECT set_config('timezone', 'UTC', TRUE);

CREATE TEMP TABLE moved_runs ON COMMIT DROP AS
SELECT r.*, nextval(pg_get_serial_sequence('change_receipts', 'id')) AS receipt_id
FROM (SELECT * FROM rule_apply_runs ORDER BY id) r;

INSERT INTO change_receipts (id, user_id, origin, operation_hash, request_digest, created_at)
SELECT receipt_id, user_id, CASE WHEN scope IN ('organize', 'auto') THEN scope ELSE 'rules' END,
       sha256(convert_to('rule_apply_run:' || id, 'UTF8')), sha256(convert_to('rule_apply_run:' || id, 'UTF8')), created_at
FROM moved_runs;

-- A run that was undone gets the receipt of its undo.
INSERT INTO change_receipts (user_id, origin, undo_of, operation_hash, request_digest, created_at)
SELECT user_id, CASE WHEN scope IN ('organize', 'auto') THEN scope ELSE 'rules' END, receipt_id,
       sha256(convert_to('rule_apply_undo:' || id, 'UTF8')), sha256(convert_to('rule_apply_undo:' || id, 'UTF8')), undone_at
FROM moved_runs WHERE undone_at IS NOT NULL ORDER BY id;

-- Undo goes backwards, so the categories a run made come before its entries.
-- One the owner edited since is theirs to keep.
INSERT INTO record_changes (receipt_id, table_name, row_id, after)
SELECT r.receipt_id, 'categories', c.id, to_jsonb(c)
FROM moved_runs r CROSS JOIN LATERAL unnest(r.created_categories) WITH ORDINALITY AS made (id, n)
JOIN categories c ON c.id = made.id AND c.deleted_at IS NULL AND c.updated_at = c.created_at
ORDER BY r.id, made.n;

-- A run kept only what its entries were before. What it wrote is still there
-- when nothing changed the entry since. Otherwise both sides say what was
-- before: such an entry stays as it is.
INSERT INTO record_changes (receipt_id, table_name, row_id, owner_id, before, after)
SELECT r.receipt_id, 'transactions', t.id, t.user_id, prev.row,
       CASE WHEN t.updated_at = c.applied_updated_at AND t.deleted_at IS NULL
            THEN (SELECT jsonb_object_agg(key, to_jsonb(t) -> key) FROM jsonb_object_keys(prev.row) key)
            ELSE prev.row END
FROM moved_runs r
JOIN rule_apply_changes c ON c.run_id = r.id
JOIN transactions t ON t.id = c.transaction_id
CROSS JOIN LATERAL (SELECT jsonb_build_object(
    'category_id', c.prev_category_id, 'categorization_method', c.prev_categorization_method,
    'categorization_rule_id', c.prev_categorization_rule_id, 'merchant_name', c.prev_merchant_name,
    'hidden_at', c.prev_hidden_at, 'tags', c.prev_tags, 'auto_tags', c.prev_auto_tags) AS row) prev
ORDER BY c.id;

DROP TABLE rule_apply_changes;
DROP TABLE rule_apply_runs;

-- As before, except that the category of an entry and who chose it are noted
-- together. Undoing the choice alone must not touch a category chosen later.
CREATE OR REPLACE FUNCTION record_change() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    old_row JSONB := CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END;
    new_row JSONB := CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END;
    whole JSONB := coalesce(new_row, old_row);
    choice TEXT[] := '{}';
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF TG_TABLE_NAME = 'transactions'
           AND (old_row -> 'category_id', old_row -> 'categorization_method') IS DISTINCT FROM (new_row -> 'category_id', new_row -> 'categorization_method') THEN
            choice := '{category_id,categorization_method}';
        END IF;
        SELECT jsonb_object_agg(key, value), jsonb_object_agg(key, whole -> key)
          INTO old_row, new_row
          FROM jsonb_each(old_row)
         WHERE key = ANY (choice) OR key <> 'updated_at' AND value IS DISTINCT FROM whole -> key;
        IF old_row IS NULL THEN
            RETURN NULL;
        END IF;
    END IF;
    INSERT INTO record_changes (receipt_id, table_name, row_id, owner_id, before, after)
    VALUES (current_setting('offbook.receipt_id')::BIGINT, TG_TABLE_NAME,
            (whole ->> 'id')::BIGINT, (whole ->> 'user_id')::BIGINT, old_row, new_row);
    RETURN NULL;
END $$;
