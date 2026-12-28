-- Several named MCP keys per user (#957). Each stored digest moves as it is, so
-- a connected assistant keeps working. When that key was created and last used
-- was never recorded, so both stay empty.
CREATE TABLE mcp_keys (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    key_hash TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ
);
CREATE INDEX mcp_keys_user_id_idx ON mcp_keys (user_id);

INSERT INTO mcp_keys (user_id, name, key_hash)
SELECT id, 'Existing key', mcp_key_hash FROM users WHERE mcp_key_hash IS NOT NULL ORDER BY id;

ALTER TABLE users DROP COLUMN mcp_key_hash;
