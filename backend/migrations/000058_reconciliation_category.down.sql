-- Preserve the seed if a ledger row or another user record references it.
DELETE FROM categories AS c
WHERE c.user_id IS NULL AND c.is_system AND c.slug = 'reconciliation'
  AND NOT EXISTS (
      SELECT 1 FROM transactions WHERE category_id = c.id
      UNION ALL SELECT 1 FROM categorization_rules WHERE category_id = c.id
      UNION ALL SELECT 1 FROM transaction_splits WHERE category_id = c.id
      UNION ALL SELECT 1 FROM budgets WHERE category_id = c.id
      UNION ALL SELECT 1 FROM categories WHERE parent_id = c.id
      UNION ALL SELECT 1 FROM plaid_category_map WHERE category_id = c.id
      UNION ALL SELECT 1 FROM ai_categorization_verdicts WHERE category_id = c.id
      UNION ALL SELECT 1 FROM rule_apply_changes WHERE prev_category_id = c.id
  );
