ALTER TABLE users
    ADD COLUMN mcp_key_hash TEXT UNIQUE,
    ADD COLUMN mcp_household_id BIGINT,
    ADD CONSTRAINT mcp_household_requires_key CHECK (mcp_household_id IS NULL OR mcp_key_hash IS NOT NULL);
