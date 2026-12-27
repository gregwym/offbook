# ADR 0049: One table for what banks and files said

## Status

Accepted for [#1077](https://github.com/gregwym/offbook/issues/1077). Replaces where [ADR 0032](0032-activity-evidence.md), [ADR 0045](0045-one-connection-per-account.md) and [ADR 0046](0046-private-fields-with-their-rows.md) say records are stored and how an entry is recognized. Their rules for matching, taking over and undoing stay.

## Context

One entry in the books can have many origins: the pending and the posted charge, the same purchase from an older and a newer connection, and the line of a statement. The schema did not say so. What a bank sent was in `plaid_source_rows`, the lines of files were in `activity_evidence`, and a bank record that needed a decision was in both. The entry itself also carried one bank ID and one file ID, so taking over an account meant rewriting the IDs of its entries, and a trade needed two made-up IDs for its two sides. The details of an entry showed only what Plaid had sent. Records of a connection that was replaced before it was set up belonged to no entry at all.

## Decision

**`source_records` holds everything that came in**: one row for each version of a bank record and for each line of a file. It keeps the original, where it came from, what became of it (`outcome`, `reason`) and the entry it stands behind. Many records can point to one entry. A trade is one record with a holding side and a cash side.

Several lines of a file can add up to one entry of a bank. Each points to that entry with the reason `day_total`. The other way round, a bank record can be the total of several entries that a file made. It points to the first and lists all of them in `total_of`, as they were when it matched. That is a decision, so later syncs, corrections and withdrawals read it and never work it out again from amounts ([ADR 0057](0057-stock-plan-statements.md)).

A line that only repeats another line of its file points to the entry of that line with the reason `repeated_line`. It lets the same file find its lines again, counts in no total and supports no entry by itself.

**An entry carries no ID from outside.** The record that is `current` says which entry a bank ID or a file line stands for now. There is one for each ID in an account. The pending version, the ID of an older connection and an import that was undone stay as history and are no longer current.

**The details of an entry list all of its sources**, whichever bank or file they came from, and follow the entry when it moves to another account. The Sources list of an account shows the same records with what was not booked and why.

## Alternatives

- *Keep both tables and add a view.* Every write path would still choose a table, and a bank record with a decision would still be in both.
- *A link table between records and entries.* A record stands behind one entry or the two sides of one trade. Only a bank's total of a day's shares can be more, and one list on the record holds that.

## Consequences

A newer connection that takes over an account adds records and leaves the entries alone.

Migration 92 moves the lines of files and the IDs on entries into the one table. An ID without a saved original gets a record that says so. Records of a connection that never finished its setup join the entry of the same account, day, asset and amount, one to one, equal names first. No entry, balance or category changes.

See `TestMigration000092_OneTableForWhatSourcesSaid`, `TestReplacingAConnection`, `TestReconcileSources_HTTP` and `TestPlaidSecurityTransfers_ReplayFromRetainedSources`.
