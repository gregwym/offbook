-- Loan payments on the ledger: a payment received on the loan account is
-- applied to interest, escrow and fees, and what remains reduces the principal
-- (#1247). Each ledger row points at the loan payment it belongs to and says
-- which part of it the row is. The old one-to-one principal link is replaced.
INSERT INTO categories (name, slug, icon, color, is_system, parent_id)
SELECT v.name, v.slug, v.icon, v.color, TRUE, p.id
FROM (VALUES
    ('Mortgage Interest', 'mortgage-interest', 'percent', '#8B5CF6'),
    ('Escrow',            'escrow',            'landmark', '#14B8A6')
) AS v(name, slug, icon, color)
JOIN categories p ON p.slug = 'housing' AND p.deleted_at IS NULL
ON CONFLICT (slug) WHERE deleted_at IS NULL DO UPDATE
SET parent_id = EXCLUDED.parent_id, is_system = TRUE;

ALTER TABLE transactions
    ADD COLUMN loan_payment_id BIGINT NULL REFERENCES loan_payments(id) ON DELETE SET NULL,
    ADD COLUMN loan_payment_part TEXT NULL
        CHECK (loan_payment_part IS NULL OR loan_payment_part IN ('receipt', 'interest', 'escrow', 'fees'));

CREATE INDEX idx_transactions_loan_payment ON transactions (loan_payment_id) WHERE loan_payment_id IS NOT NULL;

ALTER TABLE loan_payments DROP COLUMN principal_transaction_id;
