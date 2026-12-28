-- ADR 0047: a stock split changes how many units a holding has and not what it
-- is worth. It has its own category under Investments, so that it is neither
-- income nor a deposit.
INSERT INTO categories (name, slug, icon, color, is_system, parent_id)
SELECT 'Stock Splits', 'stock-splits', 'split', '#64748B', TRUE, p.id
FROM categories p WHERE p.slug = 'investments' AND p.deleted_at IS NULL
ON CONFLICT (slug) WHERE deleted_at IS NULL DO UPDATE SET parent_id = EXCLUDED.parent_id, is_system = TRUE;

-- The list has two levels. What an existing category of that name held moves
-- up next to it.
UPDATE categories c SET parent_id = p.parent_id
FROM categories p
WHERE p.id = c.parent_id AND p.slug = 'stock-splits' AND p.deleted_at IS NULL;
