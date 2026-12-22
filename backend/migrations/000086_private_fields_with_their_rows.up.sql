-- Original bank records, original statement lines and account identity details
-- lived in one untyped side table with no foreign keys. Keep each of them with
-- the row it describes. Triggers that cleaned up after deletes go away: the
-- columns go with their row and the identity details cascade.

ALTER TABLE plaid_source_rows
    ADD COLUMN payload TEXT NOT NULL DEFAULT '',
    ADD COLUMN security TEXT NOT NULL DEFAULT '',
    ADD COLUMN original_description TEXT,
    ADD COLUMN original_description_at TIMESTAMPTZ;

UPDATE plaid_source_rows s SET
    payload = COALESCE(f.payload, ''),
    security = COALESCE(f.security, ''),
    original_description = f.description,
    original_description_at = f.description_at
FROM (
    SELECT entity_id,
           max(value) FILTER (WHERE field_name = 'payload') AS payload,
           max(value) FILTER (WHERE field_name = 'security') AS security,
           max(value) FILTER (WHERE field_name = 'original_description') AS description,
           max(created_at) FILTER (WHERE field_name = 'original_description') AS description_at
    FROM pii_store WHERE entity_type = 'plaid_source_row' GROUP BY entity_id
) f WHERE f.entity_id = s.id;

ALTER TABLE activity_evidence ADD COLUMN original TEXT NOT NULL DEFAULT '{}';

UPDATE activity_evidence e SET original = p.value
FROM pii_store p
WHERE p.entity_type = 'activity_evidence' AND p.field_name = 'original' AND p.entity_id = e.id;

CREATE TABLE account_identities (
    account_id     BIGINT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    holder_name    TEXT NOT NULL DEFAULT '',
    account_number TEXT NOT NULL DEFAULT '',
    routing_number TEXT NOT NULL DEFAULT '',
    address        TEXT NOT NULL DEFAULT '',
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO account_identities (account_id, holder_name, account_number, routing_number, address, updated_at)
SELECT p.entity_id,
       COALESCE(max(p.value) FILTER (WHERE p.field_name = 'holder_name'), ''),
       COALESCE(max(p.value) FILTER (WHERE p.field_name = 'account_number'), ''),
       COALESCE(max(p.value) FILTER (WHERE p.field_name = 'routing_number'), ''),
       COALESCE(max(p.value) FILTER (WHERE p.field_name = 'address'), ''),
       max(p.updated_at)
FROM pii_store p JOIN accounts a ON a.id = p.entity_id
WHERE p.entity_type = 'account'
GROUP BY p.entity_id;

DROP TRIGGER delete_plaid_source_payload ON plaid_source_rows;
DROP FUNCTION delete_plaid_source_payload();
DROP TRIGGER delete_activity_payload ON activity_evidence;
DROP FUNCTION delete_activity_payload();
DROP TABLE pii_store;
