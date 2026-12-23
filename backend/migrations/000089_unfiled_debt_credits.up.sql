-- Money in on a card or loan is a repayment, a refund or a reward. Until it has
-- a category nobody knows which, so it counts as neither income nor spending.
CREATE OR REPLACE VIEW spend_lines AS
SELECT t.id, t.user_id, t.account_id, t.kind,
       (txn_in_uncounted_category(t.category_id) OR t.hidden_at IS NOT NULL
          OR t.category_id IS NULL AND t.amount > 0 AND a.account_type IN ('credit_card', 'loan')) AS is_transfer,
       t.transaction_date, t.deleted_at, t.category_id, t.amount,
       (t.amount > 0 AND t.category_id IS NOT NULL
          AND NOT txn_in_income_category(t.category_id)
          AND NOT txn_in_uncounted_category(t.category_id)) AS is_refund
FROM transactions t
JOIN accounts a ON a.id = t.account_id
WHERE (NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = t.id)
   OR NOT txn_splits_consistent(t.id, t.amount))
UNION ALL
SELECT t.id, t.user_id, t.account_id, t.kind,
       (txn_in_uncounted_category(s.category_id) OR t.hidden_at IS NOT NULL
          OR s.category_id IS NULL AND s.amount > 0 AND a.account_type IN ('credit_card', 'loan')) AS is_transfer,
       t.transaction_date, t.deleted_at, s.category_id, s.amount,
       (s.amount > 0 AND s.category_id IS NOT NULL
          AND NOT txn_in_income_category(s.category_id)
          AND NOT txn_in_uncounted_category(s.category_id)) AS is_refund
FROM transactions t
JOIN accounts a ON a.id = t.account_id
JOIN transaction_splits s ON s.transaction_id = t.id
WHERE txn_splits_consistent(t.id, t.amount);
