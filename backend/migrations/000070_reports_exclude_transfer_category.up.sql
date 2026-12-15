-- #814: reports decide "transfer" by category only. The Transfers category
-- (and its subcategories) is what bank mapping, rules and the user already
-- set on moved money. Guessing pairs from opposite amounts at read time
-- (txn_is_proposed_transfer, #371) excluded unrelated rows that happened to
-- share an amount, and scanned the user's whole ledger for every line.
-- Confirming a pair now also moves both rows into Transfers, so the stored
-- is_transfer flag no longer needs to drive reports. Possible transfers on
-- the Transactions page are computed in Go and are unchanged.
CREATE OR REPLACE FUNCTION txn_in_transfer_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (
    SELECT c.id FROM categories c
    LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug = 'transfer' OR p.slug = 'transfer'
  ), FALSE)
$$;

CREATE OR REPLACE VIEW spend_lines AS
SELECT t.id, t.user_id, t.account_id, t.kind,
       (txn_in_transfer_category(t.category_id) OR t.hidden_at IS NOT NULL) AS is_transfer,
       t.transaction_date, t.deleted_at, t.category_id, t.amount,
       (t.amount > 0 AND t.category_id IS NOT NULL AND t.category_id NOT IN
          (SELECT id FROM categories WHERE slug IN ('income', 'transfer'))) AS is_refund
FROM transactions t
WHERE NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = t.id)
   OR NOT txn_splits_consistent(t.id, t.amount)
UNION ALL
SELECT t.id, t.user_id, t.account_id, t.kind,
       (txn_in_transfer_category(s.category_id) OR t.hidden_at IS NOT NULL) AS is_transfer,
       t.transaction_date, t.deleted_at, s.category_id, s.amount,
       (s.amount > 0 AND s.category_id IS NOT NULL AND s.category_id NOT IN
          (SELECT id FROM categories WHERE slug IN ('income', 'transfer'))) AS is_refund
FROM transactions t
JOIN transaction_splits s ON s.transaction_id = t.id
WHERE txn_splits_consistent(t.id, t.amount);

DROP FUNCTION txn_is_proposed_transfer(transactions);
