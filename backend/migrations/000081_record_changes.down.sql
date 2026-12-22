DROP FUNCTION record_change() CASCADE;
DROP TABLE record_changes;

-- The old format cannot hold generic changes.
UPDATE change_receipts SET undo_of = NULL WHERE legacy_changes IS NULL;
DELETE FROM change_receipts WHERE legacy_changes IS NULL;
ALTER TABLE change_receipts ALTER COLUMN legacy_changes SET NOT NULL;
ALTER TABLE change_receipts RENAME COLUMN legacy_changes TO changes;
ALTER TABLE change_receipts RENAME TO correction_receipts;

ALTER TABLE users RENAME CONSTRAINT users_mcp_key_hash_key TO users_mcp_unified_key_hash_key;
ALTER TABLE users RENAME COLUMN mcp_key_hash TO mcp_unified_key_hash;
ALTER TABLE users
    ADD COLUMN mcp_debug_key_hash TEXT UNIQUE,
    ADD COLUMN mcp_key_hash TEXT UNIQUE,
    ADD COLUMN mcp_household_id BIGINT,
    ADD CONSTRAINT mcp_household_requires_key CHECK (mcp_household_id IS NULL OR mcp_key_hash IS NOT NULL);
