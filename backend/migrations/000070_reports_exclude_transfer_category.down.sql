-- Restore the 000042 matcher, the 000037 category check and the 000038 view.
CREATE OR REPLACE FUNCTION txn_is_proposed_transfer(t transactions)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT t.kind = 'flow'
     AND NOT t.is_transfer
     AND t.transfer_pair_id IS NULL
     AND EXISTS (
       SELECT 1 FROM transactions o
       WHERE o.user_id = t.user_id
         AND o.deleted_at IS NULL
         AND o.kind = 'flow'
         AND NOT o.is_transfer
         AND o.transfer_pair_id IS NULL
         AND o.id <> t.id
         AND o.account_id <> t.account_id
         AND o.asset_id = t.asset_id
         AND o.amount = -t.amount
         AND ABS(o.transaction_date - t.transaction_date) <= 3
         AND NOT EXISTS (
           SELECT 1 FROM transfer_match_dismissals d
           WHERE d.user_id = t.user_id
             AND d.deleted_at IS NULL
             AND d.transaction_low_id = LEAST(o.id, t.id)
             AND d.transaction_high_id = GREATEST(o.id, t.id)
         )
     )
$$;

CREATE OR REPLACE FUNCTION txn_in_transfer_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (SELECT id FROM categories WHERE slug = 'transfer'), FALSE)
$$;

CREATE OR REPLACE VIEW spend_lines AS
SELECT t.id, t.user_id, t.account_id, t.kind,
       (t.is_transfer OR txn_is_proposed_transfer(t) OR txn_in_transfer_category(t.category_id) OR t.hidden_at IS NOT NULL) AS is_transfer,
       t.transaction_date, t.deleted_at, t.category_id, t.amount,
       (t.amount > 0 AND t.category_id IS NOT NULL AND t.category_id NOT IN
          (SELECT id FROM categories WHERE slug IN ('income', 'transfer'))) AS is_refund
FROM transactions t
WHERE NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = t.id)
   OR NOT txn_splits_consistent(t.id, t.amount)
UNION ALL
SELECT t.id, t.user_id, t.account_id, t.kind,
       (t.is_transfer OR txn_is_proposed_transfer(t) OR txn_in_transfer_category(s.category_id) OR t.hidden_at IS NOT NULL) AS is_transfer,
       t.transaction_date, t.deleted_at, s.category_id, s.amount,
       (s.amount > 0 AND s.category_id IS NOT NULL AND s.category_id NOT IN
          (SELECT id FROM categories WHERE slug IN ('income', 'transfer'))) AS is_refund
FROM transactions t
JOIN transaction_splits s ON s.transaction_id = t.id
WHERE txn_splits_consistent(t.id, t.amount);
