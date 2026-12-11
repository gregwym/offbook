DROP TABLE plaid_transaction_links;
DROP TABLE plaid_account_links;
DROP INDEX ix_accounts_plaid_persistent;
ALTER TABLE accounts DROP COLUMN plaid_persistent_id;
