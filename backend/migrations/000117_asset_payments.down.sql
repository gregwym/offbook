-- Rows filed under Fixed assets become uncategorized, as the category goes.
UPDATE transactions SET category_id = NULL
WHERE category_id IN (
    SELECT c.id FROM categories c LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug = 'fixed-assets' OR p.slug = 'fixed-assets');
UPDATE transaction_splits SET category_id = NULL
WHERE category_id IN (
    SELECT c.id FROM categories c LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug = 'fixed-assets' OR p.slug = 'fixed-assets');
UPDATE categories SET deleted_at = now()
WHERE slug = 'fixed-assets' AND deleted_at IS NULL AND is_system = TRUE;

DROP INDEX IF EXISTS idx_transaction_splits_fixed_asset_account_id;
DROP INDEX IF EXISTS idx_transactions_fixed_asset_account_id;
ALTER TABLE transaction_splits DROP COLUMN fixed_asset_account_id;
ALTER TABLE transactions DROP COLUMN fixed_asset_account_id;

CREATE OR REPLACE FUNCTION txn_in_uncounted_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (
    SELECT c.id FROM categories c
    LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug IN ('transfer', 'investments')
       OR p.slug IN ('transfer', 'investments')
  ), FALSE)
$$;
