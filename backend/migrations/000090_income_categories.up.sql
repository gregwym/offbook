-- ADR 0047: what money earns belongs under Income, as Interest, Dividends and
-- Rewards. Investments keeps the trades, which are neither income nor
-- spending.
INSERT INTO categories (name, slug, icon, color, is_system, parent_id)
SELECT v.name, v.slug, v.icon, v.color, TRUE, p.id
FROM (VALUES
    ('Interest',  'interest',  'percent', '#0EA5E9'),
    ('Dividends', 'dividends', 'coins',   '#16A34A'),
    ('Rewards',   'rewards',   'gift',    '#D97706')
) AS v(name, slug, icon, color)
JOIN categories p ON p.slug = 'income' AND p.deleted_at IS NULL
ON CONFLICT (slug) WHERE deleted_at IS NULL DO UPDATE SET parent_id = EXCLUDED.parent_id, is_system = TRUE;

-- The list has two levels. What an existing category of that name held moves
-- up next to it, and so does what else was kept under Investments: it counted
-- as income there.
UPDATE categories c SET parent_id = income.id
FROM categories p, categories income
WHERE p.id = c.parent_id AND p.deleted_at IS NULL AND c.deleted_at IS NULL
  AND income.slug = 'income' AND income.deleted_at IS NULL
  AND (p.slug IN ('interest', 'dividends', 'rewards')
       OR p.slug = 'investments' AND c.slug NOT IN ('investment-buys', 'investment-sells'));

UPDATE plaid_category_map m SET category_id = c.id
FROM (VALUES ('INCOME_INTEREST_EARNED', 'interest'), ('INCOME_DIVIDENDS', 'dividends')) AS v(detailed, slug)
JOIN categories c ON c.slug = v.slug AND c.deleted_at IS NULL
WHERE m.plaid_primary = 'INCOME' AND m.plaid_detailed = v.detailed;

CREATE OR REPLACE FUNCTION txn_in_income_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (
    SELECT c.id FROM categories c
    LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug = 'income' OR p.slug = 'income'
  ), FALSE)
$$;

-- What is neither income nor spending: Transfer and Investments with their
-- subcategories.
CREATE OR REPLACE FUNCTION txn_in_uncounted_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (
    SELECT c.id FROM categories c
    LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug IN ('transfer', 'investments') OR p.slug IN ('transfer', 'investments')
  ), FALSE)
$$;

-- File what is already in the book. What the owner, a rule or a model decided
-- stays. updated_at stays too: undoing an import compares it.
--
-- The kind the bank reported, for what went to Income as a whole.
UPDATE transactions t SET category_id = c.id
FROM plaid_source_rows s, categories income, categories c
WHERE t.categorization_method = 'plaid_default' AND t.deleted_at IS NULL AND t.amount > 0
  AND income.slug = 'income' AND income.deleted_at IS NULL AND t.category_id = income.id
  AND s.transaction_id = t.id AND s.outcome = 'booked' AND s.event <> 'removed' AND s.payload <> ''
  AND c.deleted_at IS NULL
  AND c.slug = CASE
        WHEN s.product = 'investment' THEN CASE lower(s.payload::jsonb ->> 'subtype')
            WHEN 'interest' THEN 'interest'
            WHEN 'long-term capital gain' THEN 'dividends'
            WHEN 'short-term capital gain' THEN 'dividends'
            WHEN 'unqualified gain' THEN 'dividends' END
        WHEN s.payload::jsonb -> 'personal_finance_category' ->> 'detailed' = 'INCOME_INTEREST_EARNED' THEN 'interest' END;

-- The name, for what a broker reported as a deposit or a bare transfer. The
-- words are those of incomeNamed in service/filing.go.
UPDATE transactions t SET category_id = c.id, categorization_method = 'plaid_default'
FROM plaid_source_rows s, categories c
WHERE t.kind = 'flow' AND t.deleted_at IS NULL AND t.amount >= 0 AND t.transfer_pair_id IS NULL
  AND (t.category_id IS NULL AND t.categorization_method IS NULL
       OR t.categorization_method = 'plaid_default'
          AND t.category_id IN (SELECT id FROM categories WHERE slug = 'transfer'))
  AND s.transaction_id = t.id AND s.product = 'investment' AND s.outcome = 'booked' AND s.payload <> ''
  AND (lower(s.payload::jsonb ->> 'subtype') = 'deposit'
       OR lower(s.payload::jsonb ->> 'type') = 'transfer' AND lower(s.payload::jsonb ->> 'subtype') = 'transfer')
  AND c.deleted_at IS NULL
  AND c.slug = CASE
        WHEN t.description ~* '\m(dividends?|div)\M|\mrec [0-9/]+ pay [0-9/]+' THEN 'dividends'
        WHEN t.description ~* '\minterest\M' THEN 'interest'
        WHEN t.description ~* '\m(rewards?|rebates?|cash ?back)\M' THEN 'rewards' END;

-- The reward a card paid, by the words of cardRewardWords. Banks report it as
-- a transfer or as general income. A repayment is never one.
UPDATE transactions t SET category_id = c.id, categorization_method = 'plaid_default'
FROM categories c
WHERE t.kind = 'flow' AND t.deleted_at IS NULL AND t.amount > 0 AND t.transfer_pair_id IS NULL
  AND (t.category_id IS NULL AND t.categorization_method IS NULL OR t.categorization_method = 'plaid_default')
  AND concat_ws(' ', t.merchant_name, t.description) ~* '\mcash ?back (rewards?|bonus|credit|redemption)\M|\m(cash|rewards?) redemption\M|\mrewards? credit\M'
  AND NOT EXISTS (SELECT 1 FROM plaid_source_rows s WHERE s.transaction_id = t.id
                  AND (s.product = 'investment'
                       OR s.payload <> '' AND s.payload::jsonb -> 'personal_finance_category' ->> 'primary' = 'LOAN_PAYMENTS'))
  AND c.slug = 'rewards' AND c.deleted_at IS NULL;
