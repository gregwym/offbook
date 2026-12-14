DELETE FROM plaid_category_map WHERE plaid_detailed IN ('INCOME_SALARY','GENERAL_MERCHANDISE_ELECTRONICS','GENERAL_SERVICES_AUTOMOTIVE');
ALTER TABLE rule_apply_runs DROP COLUMN created_categories;
DELETE FROM ai_categorization_verdicts WHERE pattern IS NOT NULL;
ALTER TABLE ai_categorization_verdicts DROP COLUMN pattern, ALTER COLUMN category_id SET NOT NULL;
UPDATE user_settings SET auto_categorize=false;
ALTER TABLE user_settings DROP COLUMN categorize_since;
