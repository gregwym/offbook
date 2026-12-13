BEGIN;
-- One active decision per original occurrence. A ledger row can have many supporters.
CREATE TABLE activity_evidence (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    source TEXT NOT NULL,
    source_key TEXT NOT NULL,
    digest TEXT NOT NULL,
    reference_digest TEXT,
    job_id BIGINT REFERENCES ingestion_jobs(id) ON DELETE CASCADE,
    line INTEGER NOT NULL,
    asset_id BIGINT NOT NULL REFERENCES assets(id),
    amount NUMERIC(30,18) NOT NULL,
    posted DATE NOT NULL,
    transaction_id BIGINT REFERENCES transactions(id) ON DELETE SET NULL,
    decision TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    withdrawn_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX active_evidence_key ON activity_evidence(user_id,account_id,source,source_key)
    WHERE withdrawn_at IS NULL;
CREATE INDEX active_evidence_reference ON activity_evidence(user_id,account_id,reference_digest)
    WHERE withdrawn_at IS NULL AND reference_digest IS NOT NULL;
CREATE INDEX evidence_transactions ON activity_evidence(transaction_id);
CREATE INDEX evidence_jobs ON activity_evidence(job_id);
CREATE FUNCTION delete_activity_payload() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM pii_store WHERE entity_type='activity_evidence' AND entity_id=OLD.id;
    RETURN OLD;
END;
$$;
CREATE TRIGGER delete_activity_payload AFTER DELETE ON activity_evidence
    FOR EACH ROW EXECUTE FUNCTION delete_activity_payload();

-- Receipt belongs to the existing import, including after undo.
ALTER TABLE ingestion_jobs ADD COLUMN reconciliation JSONB;
ALTER TABLE account_balance_observations ADD COLUMN report_kind TEXT;
CREATE TABLE activity_asset_choices (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    asset_id BIGINT NOT NULL REFERENCES assets(id),
    chosen_asset_id BIGINT REFERENCES assets(id),
    PRIMARY KEY (user_id,account_id,asset_id)
);
COMMIT;
