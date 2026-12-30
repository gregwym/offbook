ALTER TABLE loan_payments ADD COLUMN principal_transaction_id BIGINT NULL REFERENCES transactions(id) ON DELETE SET NULL;
DROP INDEX IF EXISTS idx_transactions_loan_payment;
ALTER TABLE transactions DROP COLUMN loan_payment_part, DROP COLUMN loan_payment_id;
DELETE FROM categories WHERE slug IN ('mortgage-interest', 'escrow') AND is_system = TRUE;
