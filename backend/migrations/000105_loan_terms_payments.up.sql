-- Loan terms and payment breakdowns read from statements or entered by hand
-- (#1242). Terms are dated facts; the terms on any day and their history are
-- worked out when read. Payments keep how each payment was applied. Undoing an
-- import removes the rows that import wrote.
CREATE TABLE loan_terms (
    id                     BIGSERIAL PRIMARY KEY,
    user_id                BIGINT NOT NULL REFERENCES users(id),
    account_id             BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    effective_on           DATE NOT NULL,
    rate                   NUMERIC(18, 8) NULL,
    rate_type              TEXT NULL CHECK (rate_type IS NULL OR rate_type IN ('fixed', 'variable')),
    rate_changes_on        DATE NULL,
    principal_and_interest NUMERIC(30, 18) NULL,
    escrow                 NUMERIC(30, 18) NULL,
    matures_on             DATE NULL,
    interest_only_until    DATE NULL,
    opened_on              DATE NULL,
    original_amount        NUMERIC(30, 18) NULL,
    credit_limit           NUMERIC(30, 18) NULL,
    escrow_balance         NUMERIC(30, 18) NULL,
    source                 TEXT NOT NULL CHECK (source IN ('statement', 'corrected', 'manual')),
    import_job_id          BIGINT NULL REFERENCES ingestion_jobs(id) ON DELETE SET NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_loan_terms_account_day ON loan_terms (user_id, account_id, effective_on);
CREATE INDEX idx_loan_terms_import_job ON loan_terms (import_job_id) WHERE import_job_id IS NOT NULL;

CREATE TABLE loan_payments (
    id                      BIGSERIAL PRIMARY KEY,
    user_id                 BIGINT NOT NULL REFERENCES users(id),
    account_id              BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    payment_date            DATE NOT NULL,
    total                   NUMERIC(30, 18) NULL,
    principal               NUMERIC(30, 18) NULL,
    interest                NUMERIC(30, 18) NULL,
    escrow                  NUMERIC(30, 18) NULL,
    fees                    NUMERIC(30, 18) NULL,
    unapplied               NUMERIC(30, 18) NULL,
    source                  TEXT NOT NULL CHECK (source IN ('statement', 'manual')),
    import_job_id           BIGINT NULL REFERENCES ingestion_jobs(id) ON DELETE SET NULL,
    import_job_ids          BIGINT[] NOT NULL DEFAULT '{}',
    principal_transaction_id BIGINT NULL REFERENCES transactions(id) ON DELETE SET NULL,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_loan_payments_account_day ON loan_payments (user_id, account_id, payment_date);
CREATE INDEX idx_loan_payments_import_job ON loan_payments (import_job_id) WHERE import_job_id IS NOT NULL;

CREATE TRIGGER record_change AFTER INSERT OR UPDATE OR DELETE ON loan_terms FOR EACH ROW
    WHEN (current_setting('offbook.receipt_id', TRUE) <> '') EXECUTE FUNCTION record_change();
CREATE TRIGGER record_change AFTER INSERT OR UPDATE OR DELETE ON loan_payments FOR EACH ROW
    WHEN (current_setting('offbook.receipt_id', TRUE) <> '') EXECUTE FUNCTION record_change();
