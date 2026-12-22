-- An account takes its data from one connection, and its entries carry that
-- connection's IDs (ADR-0045). Give entries that were matched through an
-- alias the ID the current connection uses, then drop the aliases.
CREATE TEMP TABLE renamed ON COMMIT DROP AS
SELECT t.id, t.user_id, t.account_id, x.canonical_id AS old_id, x.external_id AS new_id
FROM plaid_transaction_links x
JOIN plaid_account_links l ON l.id = x.account_link_id
JOIN plaid_items i ON i.id = l.plaid_item_id
JOIN accounts a ON a.id = l.account_id AND a.plaid_item_id = i.plaid_item_id AND a.plaid_account_id = l.external_id
JOIN transactions t ON t.user_id = x.user_id AND t.account_id = a.id
    AND t.plaid_transaction_id IN (x.canonical_id, x.canonical_id || ':cash')
WHERE x.canonical_id <> x.external_id
  AND NOT EXISTS (SELECT 1 FROM transactions o WHERE o.user_id = x.user_id
      AND o.plaid_transaction_id IN (x.external_id, x.external_id || ':cash'));

UPDATE transactions t SET
    plaid_transaction_id = r.new_id || substr(t.plaid_transaction_id, length(r.old_id) + 1),
    external_id = CASE WHEN t.external_id IN (r.old_id, r.old_id || ':cash', r.old_id || ':sec')
        THEN r.new_id || substr(t.external_id, length(r.old_id) + 1) ELSE t.external_id END
FROM renamed r WHERE t.id = r.id;

UPDATE activity_evidence e SET source_key = r.new_id
FROM (SELECT DISTINCT user_id, account_id, old_id, new_id FROM renamed) r
WHERE e.user_id = r.user_id AND e.account_id = r.account_id AND e.source = 'plaid' AND e.source_key = r.old_id;

-- A replacement whose history was still waiting for an answer matches it by
-- itself now, once the bank sends everything again.
UPDATE plaid_items i SET cursor = NULL
FROM plaid_account_links l JOIN accounts a ON a.id = l.account_id
WHERE l.plaid_item_id = i.id AND l.relinked_at IS NOT NULL AND NOT l.history_verified
  AND a.plaid_item_id = i.plaid_item_id AND a.plaid_account_id = l.external_id;

DROP TABLE plaid_transaction_links;
ALTER TABLE plaid_account_links DROP COLUMN retired, DROP COLUMN history_verified;

-- Moving money between accounts is a category, not a pair of linked rows
-- (reports have used the category alone since 000070). transfer_pair_id now
-- only links a trade with its cash.
UPDATE transactions SET category_id = (SELECT id FROM categories WHERE slug = 'transfer' AND user_id IS NULL)
WHERE is_transfer AND category_id IS NULL;
UPDATE transactions SET transfer_pair_id = NULL WHERE is_transfer;
ALTER TABLE transactions DROP COLUMN is_transfer;
DROP TABLE transfer_match_dismissals;
