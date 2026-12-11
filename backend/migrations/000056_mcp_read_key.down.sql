ALTER TABLE users
    DROP CONSTRAINT mcp_household_requires_key,
    DROP COLUMN mcp_household_id,
    DROP COLUMN mcp_key_hash;
