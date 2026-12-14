ALTER TABLE transactions ADD COLUMN auto_tags TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE rule_apply_changes ADD COLUMN prev_auto_tags TEXT[] NOT NULL DEFAULT '{}';

-- Importers never accept hand-entered tags on insert. After an edit or
-- sync, the row alone is no longer proof of who supplied the tags.
UPDATE transactions SET auto_tags = tags
WHERE tags <> '{}' AND created_at = updated_at AND kind = 'flow'
  AND ((source = 'plaid' AND plaid_transaction_id IS NOT NULL)
       OR (source IN ('csv','pdf','photo') AND import_job_id IS NOT NULL));

-- An unchanged rule application proves only the tags it actually added.
UPDATE transactions t SET auto_tags = ARRAY(
    SELECT tag FROM unnest(t.tags) AS tag WHERE NOT (tag = ANY(c.prev_tags))
)
FROM rule_apply_changes c JOIN rule_apply_runs r ON r.id = c.run_id
WHERE t.id = c.transaction_id AND t.user_id = r.user_id
  AND t.updated_at = c.applied_updated_at AND r.undone_at IS NULL
  AND t.tags <> c.prev_tags AND t.kind = 'flow';
