# ADR-0029: Group Unified actions and edit owned records

> Superseded by [ADR 0042](0042-one-change-path.md). Kept as history; the tools, keys and tests it names are gone.

## Context

[Issue 886](https://github.com/gregwym/offbook/issues/886) calls for fewer client tools and the ability to correct business relationships. A bank original and an uploaded statement both explain a posting. Their evidence and retention differ. Changing a decision alone cannot post a missing entry.

## Decision

Replace the individual Unified names and grants in [ADR-0025](0025-unified-mcp.md) with the [four-tool contract](../../README.md#connect-an-mcp-client-to-offbook). Every action is assigned explicitly. The SDK still validates each action and the inner handler rechecks the credential. Action descriptions expose the original schemas and retry hints. A client with tool-level grants can grant all of a group’s actions together. Keep clients requiring read-only access on the original read-only keys.

The owner can preview multiple edits across tables. The server selects the fields below and resolves ownership from the key. Budget history is read and restored through its locked parent. Empty strings clear optional references and goal dates on update. The record editor supports soft deletion of these business rows except the Plaid decisions. Use existing list actions for discovery and `read_records` for a selected editable row.

| Table | Required on create | Optional on create | Update |
| --- | --- | --- | --- |
| accounts | name, institution_slug, account_type | none, manual USD | name, is_active |
| transactions | account_id, transaction_date, amount | category_id | transaction_date, amount, category_id |
| categories | name | parent_id | name |
| categorization_rules | pattern, match_type | category_id, account_id, hide_matches, mark_reviewed | create fields and is_active |
| budgets | category_id, period, amount | rollover, shared | category_id, amount, rollover, is_active |
| savings_goals | name, target_amount | account_id, target_date, shared | all create fields but shared |
| plaid_transaction_links | unavailable | unavailable | confirmed_new on unmapped drafts of retired links with deleted items |

Use the domain actions for account opening balances, split replacement, transfers, observations, posting, offsets and withdrawals. Record edits accept settled, unpaired, unsplit flows. A category still in use requires resolving its references before deletion. System taxonomy may be referenced. Household permissions, original evidence, imported files, receipts, shared catalogs, login details, sessions, web-only private fields and system settings are outside the editor.

Budgets and goals belong to a person or to their household. `shared` on create chooses the household; updates, deletions and undo work on either, under the rules of the household pages: a view-only member is refused, and another household's plan does not exist for the caller. See `TestChange_SharedPlans`.

Preview uses a read-only snapshot. It shows projected edits and new flow rule effects. It cannot reserve names or promise a valid final state. Apply locks the rows, repeats the plan and rejects a different digest. An error anywhere rolls the group back. A record change in [ADR-0026](0026-correction-receipts.md) stores the approved business projection including display names, rule patterns, related IDs, exact values, budget limits and row version. It omits bank payloads, transaction notes and private account details. Reversal checks the saved resulting states, restores changed budget limits and recomputes affected transaction positions. A newly created record is soft-deleted on reversal.

## Consequences

A generic SQL interface would bypass the existing account, category, rule, flow and ledger checks. A separate tool for each business table would keep growing the client list. The scoped editor reuses those services and the operation receipt transaction. Ordinary single-action writes retain their existing retry limits. The assistant must obtain approval for each actual change. There is no new server-side prompt.

Refresh client discovery at rollout or rollback. Older builds cannot reverse the new receipt format. Retain the database and use a supporting build to reverse recorded edits. A code rollback never reverses a financial change.

See `TestMCPUnified_Records`, `TestMCPDebugKey_IndependentOwnedRead`, `TestMCPDebugDiagnostics_SavedStateWithOwningGrant` and `TestPlaidRelinkPreservesTheLedger`.
