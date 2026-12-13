# ADR-0029: Import provable bank history while a replacement is pending

Partially supersedes [ADR-0025](0025-unified-mcp.md#selected-bank-originals) for the first covered day during automatic sync. The explicit recovery and date-range preview rules remain in effect.

## Context

When an institution changes transaction IDs, a replacement can contain both older history and unresolved overlap. Waiting for a decision on each transaction held the entire import. A saved choice does not identify its author or establish that a ledger entry exists.

## Decision

Review accounts only. Keep prior transaction aliases and decisions. If coverage is complete, continue through the existing importer. Otherwise preserve the shared cursor and the existing holdings. For a complete bank fetch with unresolved overlap, check the current account binding and the payloads in that fetch. For a restored connection, use only the existing queue from undoing a replacement. A retired source left in ordinary review never enters this queue on upgrade.

Reuse the archived bank planner, owner lock, conflict checks, categorization, ledger writer and receipts. Require a trustworthy first report. Only append verified posted movements earlier than the covered period, or on its first day when the replacement accounts for every existing movement that day by bank ID. A matching amount alone cannot establish identity. Keep possible duplicates, pending links, removals, uncertain revisions and prior decisions out of automatic recovery. Preserve the opening. Use the same coverage boundary when more history arrives during the same replacement.

## Consequences

The next sync can retry incomplete history without a transaction picker. A provider that never supplies enough evidence can leave overlap pending. Replaying every retired source or matching by description and amount would risk duplicating activity. Historical corrections still need separate approval. See the synthetic relink, restoration and retained-decision cases in `TestPlaidRelinkPreservesTheLedger`.
