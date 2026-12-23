-- ADR 0047: investment activity has fixed categories. Buys and sells swap one
-- holding for another, so they are neither income nor spending. Dividends and
-- anything else kept under Investments count as income when money comes in.
INSERT INTO categories (name, slug, icon, color, is_system) VALUES
    ('Investments', 'investments', 'trending-up', '#0D9488', TRUE)
ON CONFLICT (slug) WHERE deleted_at IS NULL DO UPDATE SET parent_id = NULL, is_system = TRUE;

INSERT INTO categories (name, slug, icon, color, is_system, parent_id)
SELECT v.name, v.slug, v.icon, v.color, TRUE, p.id
FROM (VALUES
    ('Investment Buys',  'investment-buys',  'arrow-down-to-line', '#0891B2'),
    ('Investment Sells', 'investment-sells', 'arrow-up-from-line', '#7C3AED'),
    ('Dividends',        'dividends',        'coins',              '#16A34A')
) AS v(name, slug, icon, color)
JOIN categories p ON p.slug = 'investments' AND p.deleted_at IS NULL
ON CONFLICT (slug) WHERE deleted_at IS NULL DO UPDATE SET parent_id = EXCLUDED.parent_id, is_system = TRUE;

-- The list has two levels. What an existing category of that name held moves
-- up next to it.
UPDATE categories c SET parent_id = p.parent_id
FROM categories p
WHERE p.id = c.parent_id AND p.slug IN ('investment-buys', 'investment-sells', 'dividends') AND p.deleted_at IS NULL;

UPDATE plaid_category_map SET category_id = (SELECT id FROM categories WHERE slug = 'dividends' AND deleted_at IS NULL)
WHERE plaid_primary = 'INCOME' AND plaid_detailed = 'INCOME_DIVIDENDS';

CREATE OR REPLACE FUNCTION txn_in_income_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (
    SELECT c.id FROM categories c
    LEFT JOIN categories p ON p.id = c.parent_id
    WHERE (c.slug IN ('income', 'investments') OR p.slug IN ('income', 'investments'))
      AND c.slug NOT IN ('investment-buys', 'investment-sells')
  ), FALSE)
$$;

-- What is neither income nor spending: Transfer with its subcategories, buys
-- and sells.
CREATE FUNCTION txn_in_uncounted_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (
    SELECT c.id FROM categories c
    LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug IN ('transfer', 'investment-buys', 'investment-sells') OR p.slug = 'transfer'
  ), FALSE)
$$;

CREATE OR REPLACE VIEW spend_lines AS
SELECT t.id, t.user_id, t.account_id, t.kind,
       (txn_in_uncounted_category(t.category_id) OR t.hidden_at IS NOT NULL) AS is_transfer,
       t.transaction_date, t.deleted_at, t.category_id, t.amount,
       (t.amount > 0 AND t.category_id IS NOT NULL
          AND NOT txn_in_income_category(t.category_id)
          AND NOT txn_in_uncounted_category(t.category_id)) AS is_refund
FROM transactions t
WHERE NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = t.id)
   OR NOT txn_splits_consistent(t.id, t.amount)
UNION ALL
SELECT t.id, t.user_id, t.account_id, t.kind,
       (txn_in_uncounted_category(s.category_id) OR t.hidden_at IS NOT NULL) AS is_transfer,
       t.transaction_date, t.deleted_at, s.category_id, s.amount,
       (s.amount > 0 AND s.category_id IS NOT NULL
          AND NOT txn_in_income_category(s.category_id)
          AND NOT txn_in_uncounted_category(s.category_id)) AS is_refund
FROM transactions t
JOIN transaction_splits s ON s.transaction_id = t.id
WHERE txn_splits_consistent(t.id, t.amount);

-- File the trades already in the book. One the owner left uncategorized in
-- Organize stays that way. updated_at stays too: undoing an import compares it.
UPDATE transactions t
SET category_id = c.id, categorization_method = COALESCE(t.categorization_method, 'plaid_default')
FROM transactions partner, accounts a, categories c
WHERE t.kind = 'trade_leg' AND t.category_id IS NULL
  AND (t.categorization_method IS NULL OR t.source = 'manual')
  AND partner.id = t.transfer_pair_id AND partner.kind = 'trade_leg'
  AND a.id = t.account_id
  AND c.deleted_at IS NULL
  AND c.slug = CASE
        WHEN (CASE WHEN t.asset_id = a.primary_quote_asset_id THEN partner.amount ELSE t.amount END) > 0
        THEN 'investment-buys' ELSE 'investment-sells' END;
