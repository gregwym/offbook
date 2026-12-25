# ADR-0028: Separate live card balances from closed statements

Partially supersedes [ADR-0023](0023-confirm-reconciliation-differences.md), decisions 3–5 for live reports on Plaid credit cards. First openings, manual accounts, other account types and existing journal entries keep their original rules. [ADR 0052](0052-card-statements-find-repeats.md) shows the difference with a live balance as waiting for the statement.

## Context

Card balances and transactions can arrive at different times. Subtracting pending charges cannot establish which posted purchases or payments the issuer put on a statement. Choosing a cutoff by matching the amount can hide an earlier missing entry.

## Decision

Keep the current balance, transactions, pending flags and dated reports. Until there is a verified statement balance and transaction cutoff, return `statement_status: unverified` in account, reconciliation and personal data health reads. A live checkpoint retains its historical arithmetic but is never the latest reconciliation target. Exclude it from alerts and reject even an otherwise valid adjustment preview in the shared web and MCP service. The account list and both activity views distinguish missing evidence from a match.

Card reads of existing bank transaction sources expose only the Liabilities billing and consent indicators from the existing Item check. Absent consent metadata stays unknown. [Availability, consent and billing](https://plaid.com/docs/api/items/) are distinct. No new subscription, Link scope, sync request or migration is part of this change.

## Consequences

Until closing evidence is available a linked card has no actionable reconciliation checkpoint, even when a live gap persists. Balance history remains accessible. See `TestReconciliationOwnerConfirmation`, `TestBankCurrent` and the account page tests.

[ADR-0030](0030-card-openings.md) replaces only the read-only statement workflow once the owner supplies a closing balance and cutoff.

[ADR 0032](0032-activity-evidence.md) supersedes this decision for the later review of an existing statement decision.
