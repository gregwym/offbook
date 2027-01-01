-- Existing fixed_asset accounts become other accounts. Loans linked to them
-- lose the link and keep unsecured = FALSE, which is "asset not added here".
DROP INDEX IF EXISTS idx_accounts_fixed_asset_account_id;
UPDATE accounts SET account_type = 'other' WHERE account_type = 'fixed_asset';
ALTER TABLE accounts DROP CONSTRAINT accounts_account_type_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_account_type_check
    CHECK (account_type IN ('checking','savings','credit_card','loan','investment','crypto','cash','other'));
ALTER TABLE accounts DROP COLUMN fixed_asset_account_id;
