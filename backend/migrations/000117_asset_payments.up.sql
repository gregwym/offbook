-- ADR 0068: paying for a fixed asset directly is its own flow, like loan
-- principal. Fixed assets is a top-level system category, neither income nor
-- spending, and a payment or split line can point at the asset it bought
-- (#1243).
INSERT INTO categories (name, slug, icon, color, is_system, parent_id)
VALUES ('Fixed assets', 'fixed-assets', 'home', '#64748B', TRUE, NULL)
ON CONFLICT (slug) WHERE deleted_at IS NULL DO UPDATE SET parent_id = NULL, is_system = TRUE;

-- The list has two levels. An existing category of that name takes over its
-- own flows, and what was kept under it moves up next to it.
UPDATE categories c SET parent_id = p.parent_id
FROM categories p
WHERE p.id = c.parent_id AND p.slug = 'fixed-assets' AND p.deleted_at IS NULL AND c.deleted_at IS NULL;

ALTER TABLE transactions ADD COLUMN fixed_asset_account_id BIGINT REFERENCES accounts(id);
ALTER TABLE transaction_splits ADD COLUMN fixed_asset_account_id BIGINT REFERENCES accounts(id);
CREATE INDEX idx_transactions_fixed_asset_account_id ON transactions (fixed_asset_account_id)
    WHERE fixed_asset_account_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX idx_transaction_splits_fixed_asset_account_id ON transaction_splits (fixed_asset_account_id)
    WHERE fixed_asset_account_id IS NOT NULL;

-- What is neither income nor spending: Transfer, Investments and Fixed assets
-- with their subcategories. spend_lines calls this function, so its rows
-- follow without touching the view.
CREATE OR REPLACE FUNCTION txn_in_uncounted_category(cat_id BIGINT)
RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
  SELECT COALESCE(cat_id IN (
    SELECT c.id FROM categories c
    LEFT JOIN categories p ON p.id = c.parent_id
    WHERE c.slug IN ('transfer', 'investments', 'fixed-assets')
       OR p.slug IN ('transfer', 'investments', 'fixed-assets')
  ), FALSE)
$$;
