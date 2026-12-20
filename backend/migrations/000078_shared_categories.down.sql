-- Reverse #977 batch 11's catalog uniqueness. Legacy user_id provenance and
-- all category IDs/references stay intact; a rollback returns to the old
-- per-owner slug namespace and visibility rule.

BEGIN;

DROP INDEX IF EXISTS uq_categories_slug;

CREATE UNIQUE INDEX uq_categories_slug
    ON categories (COALESCE(user_id, 0), slug)
    WHERE deleted_at IS NULL;

COMMIT;
