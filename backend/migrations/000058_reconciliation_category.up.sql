INSERT INTO categories (name, slug, icon, color, is_system)
VALUES ('Reconciliation', 'reconciliation', 'scale', '#64748B', TRUE)
ON CONFLICT (COALESCE(user_id, 0), slug) WHERE deleted_at IS NULL DO NOTHING;
