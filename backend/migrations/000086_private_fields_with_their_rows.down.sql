CREATE TABLE pii_store (
    id          BIGSERIAL PRIMARY KEY,
    entity_type TEXT NOT NULL,
    entity_id   BIGINT NOT NULL,
    field_name  TEXT NOT NULL,
    value       TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (entity_type, entity_id, field_name)
);

INSERT INTO pii_store (entity_type, entity_id, field_name, value, created_at, updated_at)
SELECT 'plaid_source_row', s.id, f.name, f.value, f.at, f.at
FROM plaid_source_rows s
CROSS JOIN LATERAL (VALUES
    ('payload', s.payload, s.first_seen_at),
    ('security', NULLIF(s.security, ''), s.first_seen_at),
    ('original_description', s.original_description, s.original_description_at)
) AS f(name, value, at)
WHERE f.value IS NOT NULL;

INSERT INTO pii_store (entity_type, entity_id, field_name, value, created_at, updated_at)
SELECT 'activity_evidence', id, 'original', original, created_at, created_at FROM activity_evidence;

INSERT INTO pii_store (entity_type, entity_id, field_name, value, created_at, updated_at)
SELECT 'account', i.account_id, f.name, f.value, i.updated_at, i.updated_at
FROM account_identities i
CROSS JOIN LATERAL (VALUES
    ('holder_name', i.holder_name),
    ('account_number', i.account_number),
    ('routing_number', i.routing_number),
    ('address', i.address)
) AS f(name, value)
WHERE f.value <> '';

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

CREATE FUNCTION delete_activity_payload() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM pii_store WHERE entity_type='activity_evidence' AND entity_id=OLD.id;
    RETURN OLD;
END;
$$;

CREATE TRIGGER delete_activity_payload AFTER DELETE ON activity_evidence
    FOR EACH ROW EXECUTE FUNCTION delete_activity_payload();

ALTER TABLE plaid_source_rows
    DROP COLUMN payload,
    DROP COLUMN security,
    DROP COLUMN original_description,
    DROP COLUMN original_description_at;
ALTER TABLE activity_evidence DROP COLUMN original;
DROP TABLE account_identities;
