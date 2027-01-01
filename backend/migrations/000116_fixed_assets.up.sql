-- A home, car or other fixed asset is an account with a user-entered value,
-- and a loan may point at the asset it paid for (#1243).
ALTER TABLE accounts DROP CONSTRAINT accounts_account_type_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_account_type_check
    CHECK (account_type IN ('checking','savings','credit_card','loan','investment','crypto','cash','other','fixed_asset'));
ALTER TABLE accounts ADD COLUMN fixed_asset_account_id BIGINT REFERENCES accounts(id);
CREATE INDEX idx_accounts_fixed_asset_account_id ON accounts (fixed_asset_account_id)
    WHERE fixed_asset_account_id IS NOT NULL AND deleted_at IS NULL;
