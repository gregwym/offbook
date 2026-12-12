CREATE TABLE plaid_source_rows (
    id                    BIGSERIAL PRIMARY KEY,
    user_id               BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plaid_item_id         BIGINT NOT NULL REFERENCES plaid_items(id) ON DELETE CASCADE,
    account_id            BIGINT REFERENCES accounts(id) ON DELETE SET NULL,
    provider_account_id   TEXT NOT NULL,
    provider_id           TEXT NOT NULL,
    product               TEXT NOT NULL CHECK (product IN ('bank', 'investment')),
    event                 TEXT NOT NULL CHECK (event IN ('added', 'modified', 'removed', 'investment')),
    booked_date           TEXT NOT NULL,
    payload_digest        TEXT NOT NULL,
    first_request_id      TEXT NOT NULL,
    first_seen_at         TIMESTAMPTZ NOT NULL,
    last_seen_at          TIMESTAMPTZ NOT NULL,
    outcome               TEXT NOT NULL,
    reason                TEXT NOT NULL DEFAULT '',
    transaction_id        BIGINT REFERENCES transactions(id) ON DELETE SET NULL,
    cash_transaction_id   BIGINT REFERENCES transactions(id) ON DELETE SET NULL,
    UNIQUE (plaid_item_id, product, provider_account_id, provider_id, payload_digest)
);

CREATE INDEX plaid_source_rows_account_date
    ON plaid_source_rows (user_id, account_id, booked_date DESC, id DESC);
CREATE INDEX plaid_source_rows_transaction
    ON plaid_source_rows (transaction_id) WHERE transaction_id IS NOT NULL;
CREATE INDEX plaid_source_rows_cash_transaction
    ON plaid_source_rows (cash_transaction_id) WHERE cash_transaction_id IS NOT NULL;

-- Plaid's original descriptions can contain PII. Keep the payload in
-- pii_store and clean it up when an owner or connection is hard-deleted.
CREATE FUNCTION delete_plaid_source_payload() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM pii_store WHERE entity_type = 'plaid_source_row' AND entity_id = OLD.id;
    RETURN OLD;
END;
$$;

CREATE TRIGGER delete_plaid_source_payload
    AFTER DELETE ON plaid_source_rows
    FOR EACH ROW EXECUTE FUNCTION delete_plaid_source_payload();
