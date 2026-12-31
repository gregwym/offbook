-- Two sharing levels replace the old pair (#1283). An account shared before
-- promised only its balance in aggregates, never its transactions, so both
-- old values become reports_only: it now counts in every household report
-- without exposing merchants, holdings or line detail.
ALTER TABLE account_shares DROP CONSTRAINT account_shares_visibility_check;
UPDATE account_shares SET visibility = 'reports_only', updated_at = NOW()
 WHERE visibility IN ('balance_only', 'balance_and_txns');
ALTER TABLE account_shares
    ADD CONSTRAINT account_shares_visibility_check
    CHECK (visibility IN ('reports_only', 'full_read'));
