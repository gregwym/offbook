-- The categories stay as ordinary ones, with everything filed in them.
CREATE OR REPLACE VIEW spend_lines AS
SELECT t.id, t.user_id, t.account_id, t.kind,
       (txn_in_transfer_category(t.category_id) OR t.hidden_at IS NOT NULL) AS is_transfer,
       t.transaction_date, t.deleted_at, t.category_id, t.amount,
       (t.amount > 0 AND t.category_id IS NOT NULL
          AND NOT txn_in_income_category(t.category_id)
          AND NOT txn_in_transfer_category(t.category_id)) AS is_refund
FROM transactions t
WHERE NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = t.id)
   OR NOT txn_splits_consistent(t.id, t.amount)
UNION ALL
SELECT t.id, t.user_id, t.account_id, t.kind,
       (txn_in_transfer_category(s.category_id) OR t.hidden_at IS NOT NULL) AS is_transfer,
       t.transaction_date, t.deleted_at, s.category_id, s.amount,
       (s.amount > 0 AND s.category_id IS NOT NULL
          AND NOT txn_in_income_category(s.category_id)
          AND NOT txn_in_transfer_category(s.category_id)) AS is_refund
FROM transactions t
JOIN transaction_splits s ON s.transaction_id = t.id
WHERE txn_splits_consistent(t.id, t.amount);

DROP FUNCTION txn_in_uncounted_category(BIGINT);

CREATE OR REPLACE FUNCTION txn_in_income_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (
    SELECT c.id FROM categories c
    LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug = 'income' OR p.slug = 'income'
  ), FALSE)
$$;

UPDATE plaid_category_map SET category_id = (SELECT id FROM categories WHERE slug = 'income' AND deleted_at IS NULL)
WHERE plaid_primary = 'INCOME' AND plaid_detailed = 'INCOME_DIVIDENDS';
