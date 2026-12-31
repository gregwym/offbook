-- Scope-based authorization for MCP keys (#1272). Scopes are
-- "<book>:<category>" such as personal:totals or household:budgets. NULL is a
-- full-access key; existing keys keep working unchanged. A limited key always
-- has at least one scope.
ALTER TABLE mcp_keys
    ADD COLUMN scopes TEXT[] NULL
        CHECK (scopes IS NULL OR cardinality(scopes) > 0);
