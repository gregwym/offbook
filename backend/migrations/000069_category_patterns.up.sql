-- NULL even when the old switch was on. The first explicit confirmation
-- establishes the lower bound for daily processing.
ALTER TABLE user_settings ADD COLUMN categorize_since timestamptz;
ALTER TABLE ai_categorization_verdicts ADD COLUMN pattern jsonb,
    ALTER COLUMN category_id DROP NOT NULL;
ALTER TABLE rule_apply_runs ADD COLUMN created_categories bigint[] NOT NULL DEFAULT '{}';

INSERT INTO plaid_category_map (plaid_primary, plaid_detailed, category_id)
SELECT v.p, v.d, c.id FROM (VALUES
    ('INCOME','INCOME_SALARY','income'),
    ('GENERAL_MERCHANDISE','GENERAL_MERCHANDISE_ELECTRONICS','shopping'),
    ('GENERAL_SERVICES','GENERAL_SERVICES_AUTOMOTIVE','transportation')
) v(p,d,slug) JOIN categories c ON c.slug=v.slug AND c.is_system AND c.deleted_at IS NULL
ON CONFLICT DO NOTHING;
