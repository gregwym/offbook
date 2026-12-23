-- Transactions no longer carry a review state. What still needs the owner
-- follows from the category: it is missing, or it is a guess. The guesses are
-- the bank's categories with low confidence and entries that came back after
-- the owner deleted them.
UPDATE transactions
SET categorization_method = 'guess', categorization_rule_id = NULL
WHERE kind = 'flow' AND reviewed_at IS NULL AND category_id IS NOT NULL
  AND (categorization_method = 'plaid_default' OR restored_after_user_delete_at IS NOT NULL);

-- A rule that only marked entries reviewed does nothing any more.
UPDATE categorization_rules SET deleted_at = now()
WHERE mark_reviewed AND deleted_at IS NULL AND category_id IS NULL AND NOT hide_matches
  AND coalesce(rename_merchant, '') = '' AND cardinality(add_tags) = 0;

-- Undoing an import leaves what the owner did something to since. An entry they
-- only marked reviewed, or took the mark off, counts as changed.
UPDATE ingestion_jobs j SET reconciliation = jsonb_set(j.reconciliation, '{booked}', (
    SELECT jsonb_agg(CASE WHEN (t.reviewed_at IS NOT NULL) <> COALESCE((b.entry ->> 'reviewed')::boolean, FALSE)
                            OR t.reviewed_at > (b.entry ->> 'updated')::timestamptz
                     THEN b.entry || '{"updated": "0001-01-01T00:00:00Z"}' ELSE b.entry END ORDER BY b.position)
    FROM jsonb_array_elements(j.reconciliation -> 'booked') WITH ORDINALITY AS b(entry, position)
    LEFT JOIN transactions t ON t.id = (b.entry ->> 'id')::bigint))
WHERE jsonb_typeof(j.reconciliation -> 'booked') = 'array' AND j.reconciliation -> 'booked' <> '[]';

ALTER TABLE transactions DROP COLUMN reviewed_at;
ALTER TABLE categorization_rules DROP COLUMN mark_reviewed;
ALTER TABLE rule_apply_changes DROP COLUMN prev_reviewed_at;

-- Organize and its count on the Transactions page.
CREATE INDEX idx_transactions_unsettled ON transactions (user_id)
WHERE deleted_at IS NULL AND (categorization_method = 'guess' OR category_id IS NULL AND categorization_method IS NULL);
