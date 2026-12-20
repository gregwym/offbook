-- #977 batch 11: one instance-wide shared category catalog.
--
-- Legacy user-created categories become shared without changing their IDs or
-- the IDs referenced by transactions, splits, rules, budgets, undo history,
-- bank mappings, AI caches or analysis results. Legacy user_id values stay as
-- provenance only; the application no longer scopes category reads/writes by
-- owner and only instance administrators may maintain the catalog.
--
-- Slugs become globally unique. System/default rows keep their role slugs
-- (income, transfer, reconciliation, ...); colliding legacy custom slugs get
-- a numeric suffix. Same-name categories under different parents stay
-- separate and distinguishable; colliding siblings get a visible suffix
-- rather than being silently merged. Service validation keeps new sibling
-- names distinct per parent.

BEGIN;

-- Drop the legacy per-owner unique index first. The transaction recreates the
-- global index below, so no concurrent writer sees a partially migrated table.
DROP INDEX IF EXISTS uq_categories_slug;

DO $$
DECLARE
    r RECORD;
    candidate TEXT;
    suffix TEXT;
    base_name TEXT;
    n INTEGER;
BEGIN
    -- Keep default/system slugs first, then make legacy custom slugs globally
    -- unique while preserving every row and its ID.
    CREATE TEMP TABLE _category_slug_claims (slug TEXT PRIMARY KEY) ON COMMIT DROP;
    INSERT INTO _category_slug_claims (slug)
    SELECT slug FROM categories WHERE deleted_at IS NULL AND user_id IS NULL;

    FOR r IN
        SELECT id, slug FROM categories
        WHERE deleted_at IS NULL AND user_id IS NOT NULL
        ORDER BY id
    LOOP
        candidate := r.slug;
        n := 1;
        -- A suffixed candidate must not steal the current slug of another live
        -- row (for example B already has coffee-2 while B's coffee is renamed).
        WHILE EXISTS (SELECT 1 FROM _category_slug_claims WHERE slug = candidate)
           OR (candidate <> r.slug AND EXISTS (
                SELECT 1 FROM categories c
                WHERE c.deleted_at IS NULL AND c.id <> r.id AND c.slug = candidate
           ))
        LOOP
            n := n + 1;
            candidate := r.slug || '-' || n;
        END LOOP;
        IF candidate <> r.slug THEN
            UPDATE categories SET slug = candidate, updated_at = NOW() WHERE id = r.id;
            -- Keep cached verdicts bound to this category's new stable slug
            -- instead of letting an old colliding slug resolve to another row.
            UPDATE ai_categorization_verdicts
               SET pattern = jsonb_set(pattern, '{category_slug}', to_jsonb(candidate), false),
                   updated_at = NOW()
             WHERE category_id = r.id AND pattern IS NOT NULL
               AND pattern->>'category_slug' = r.slug;
            UPDATE classification_analysis_verdicts
               SET pattern = jsonb_set(pattern, '{category_slug}', to_jsonb(candidate), false),
                   updated_at = NOW()
             WHERE category_id = r.id AND pattern->>'category_slug' = r.slug;
        END IF;
        INSERT INTO _category_slug_claims (slug) VALUES (candidate);
    END LOOP;
    DROP TABLE _category_slug_claims;

    -- Disambiguate same-name siblings. Same name under a different parent is
    -- allowed and remains distinguishable by its hierarchy.
    CREATE TEMP TABLE _category_name_claims (
        parent_key BIGINT NOT NULL,
        lower_name TEXT NOT NULL,
        PRIMARY KEY (parent_key, lower_name)
    ) ON COMMIT DROP;

    FOR r IN
        SELECT id, parent_id, name FROM categories
        WHERE deleted_at IS NULL
        ORDER BY (user_id IS NULL) DESC, id
    LOOP
        base_name := r.name;
        candidate := LOWER(base_name);
        IF EXISTS (
            SELECT 1 FROM _category_name_claims
            WHERE parent_key = COALESCE(r.parent_id, 0) AND lower_name = candidate
        ) THEN
            n := 1;
            LOOP
                n := n + 1;
                suffix := ' (' || n || ')';
                base_name := LEFT(r.name, GREATEST(1, 60 - CHAR_LENGTH(suffix)));
                candidate := LOWER(base_name || suffix);
                EXIT WHEN NOT EXISTS (
                    SELECT 1 FROM _category_name_claims
                    WHERE parent_key = COALESCE(r.parent_id, 0) AND lower_name = candidate
                );
            END LOOP;
            UPDATE categories SET name = base_name || suffix, updated_at = NOW() WHERE id = r.id;
        END IF;
        INSERT INTO _category_name_claims (parent_key, lower_name)
        VALUES (COALESCE(r.parent_id, 0), candidate);
    END LOOP;
    DROP TABLE _category_name_claims;
END $$;

CREATE UNIQUE INDEX uq_categories_slug
    ON categories (slug)
    WHERE deleted_at IS NULL;

COMMIT;
