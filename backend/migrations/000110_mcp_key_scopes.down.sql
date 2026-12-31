-- Older versions do not know the column and would treat a limited key as full
-- access, so remove limited keys before dropping it.
DELETE FROM mcp_keys WHERE scopes IS NOT NULL;
ALTER TABLE mcp_keys DROP COLUMN scopes;
