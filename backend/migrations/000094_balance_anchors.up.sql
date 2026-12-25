-- ADR 0051: statements work out the opening and the adjustments. What the
-- account held at the bank's or the owner's first report, before any statement,
-- is noted here, because the opening it led to can then move to an earlier day.
CREATE TABLE balance_anchors (
    id             BIGSERIAL PRIMARY KEY,
    user_id        BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    account_id     BIGINT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    asset_id       BIGINT NOT NULL REFERENCES assets (id),
    observation_id BIGINT NOT NULL REFERENCES account_balance_observations (id) ON DELETE CASCADE,
    day            DATE NOT NULL,
    quantity       NUMERIC(30, 18) NOT NULL,
    starts         DATE NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (account_id, asset_id)
);

CREATE TRIGGER record_change AFTER INSERT OR UPDATE OR DELETE ON balance_anchors FOR EACH ROW
WHEN (current_setting('offbook.receipt_id', TRUE) <> '') EXECUTE FUNCTION record_change();

-- An adjustment that the owner confirmed inside a period a statement closes is
-- set aside, so that it can come back when the statement goes.
ALTER TABLE transactions
    DROP CONSTRAINT ck_transactions_deleted_by,
    ADD CONSTRAINT ck_transactions_deleted_by CHECK (deleted_by IN ('user', 'sync', 'import_undo', 'statement'));
