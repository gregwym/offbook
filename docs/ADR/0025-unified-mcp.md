# ADR-0025: Use one MCP connection with independently granted tools

> Superseded by [ADR 0042](0042-one-change-path.md). Kept as history; the tools, keys and tests it names are gone.

Accepted for the query phase of [#841](https://github.com/gregwym/offbook/issues/841).

The [four-tool contract](0029-unified-record-actions.md) supersedes individual Unified tool names and grants, including the account and daily transaction sections below.

See [direct access during iteration](#direct-access-during-iteration) for the current connection policy.

## Context

A fixed-book report key cannot trace a total to an entry. A debug key has the details but lacks the four reports. Reusing either key for broader access would change the permissions of installed clients. Replacing the debug key would disconnect them.

## Decision

Keep both read-only contracts. A signed-in user can explicitly create one unified key. Store its keyed hash in a separate nullable column. Migration 63 issues no keys. The server resolves the authenticated owner and active household on every request and rechecks access at invocation.

Register separate personal and household tools for overview, budgets, holdings and data health. A missing family membership makes a household report unavailable. Personal reports still work. Reuse the detail queries with read-oriented names. Grant live Plaid reads separately from saved originals. Never delegate session or key management. Account holder name, bank account number, routing number and address stay in the owner's web UI under [ADR-0003](0003-pii-isolation-table.md). Return selected source fields and omit opaque advisor snapshots.

For `read_advisor`, the household list and individual messages require an active membership and a thread shared with that same household. Creating a thread gives no exception. Personal queries still return the user’s private threads. The legacy debug tool retains its existing author access.

## Consequences

The gateway needs separate client identities to tell assistants apart. An upstream key bypasses its policy. Keep it only in the gateway, grant individual tools and review new definitions. Read-only hints guide discovery. The gateway administrator decides access. This phase adds no write tool and leaves [ADR-0023](0023-confirm-reconciliation-differences.md) in force.

A key survives a restart. Replacing or revoking it invalidates the previous token on the next request. The previous binary rejects unified tokens. Revoke unused keys before rollback since a later upgrade can recognize a retained hash again. Rolling back migration 63 drops unified hashes. Existing report and debug hashes remain.

See `TestMCPUnifiedAdvisor_CurrentHousehold`, `TestMCPDebugKey_IndependentOwnedRead`, `TestMCPDebugPlaidArchive_SavedOriginalOnly` and `MCPKeySection.test.tsx` for the session, book, privacy and rotation checks.

[ADR-0026](0026-correction-receipts.md) adds an owner-only historical receipt query to this catalog. Its storage changes do not enable write tools.

[ADR-0027](0027-ledger-offsets.md) extends the unified catalog with two writes. The original report and debug credentials remain read-only.

[ADR-0027, adjustment withdrawal](0027-ledger-offsets.md#adjustment-withdrawal) adds the separate withdrawal grant and expands reversal to cover withdrawals. Legacy keys remain read-only.

## Selected bank originals

The date-range archive recovery stops before covered history and requires an unresolved match draft. A missing bank entry can share the first covered day, and an older replacement can lack that draft. Expanding the automatic date range could count an existing entry twice.

For [#841](https://github.com/gregwym/offbook/issues/841), allow an explicit source ID in the correction preview. Resolve the actor's active binding or the unique retired replacement, rank revisions before selection and reuse the archive checks for cancellations, currency, pending status and exact amounts. A completed match, conflicting link or same-day flow for the same signed amount blocks selection. This can exclude genuine repeated purchases. The preview projects the effective categorization rules without returning provider text or user tags.

Only explicit source selection can cross the date cutoff and omit the draft. Keep automatic recovery and offset grants unchanged. For [#864](https://github.com/gregwym/offbook/issues/864), report fixed explanations from the existing eligibility checks only in the owner’s explicit preview. Omit provider values. Unknown or inaccessible IDs and rejected writes retain generic errors.

Extend the [ADR-0023](0023-confirm-reconciliation-differences.md) exception to a separate `recover_bank_entries` grant and reversal through `undo_correction`. Require individual owner approval for each. Rebuild the approved selection under the sync and account locks. Use the archive writer once per account, without changing openings. Commit the ledger, source links and one [correction receipt](0026-correction-receipts.md) together. Keep mapped provider text out of approvals and receipts.

Check every effective revision for that provider ID, including removals without account or ledger links. Flag an unverifiable active receipt and refuse the entire reversal. Reuse archive undo with the stored IDs and versions. Before filtering either added or modified rows, collect replacement links from both streams. A modification may supply the only pending ID for an earlier addition in the same sync. Check failed-row retries against the same withdrawal rules. Link ignored replacement captures to the deleted entry in the existing archive so a later update can omit the pending ID. Keep these links scoped to the owner, connection and account. Ordinary user deletions retain their existing replay rules. See `TestPlaidRelinkPreservesTheLedger` for MCP, sync and retry checks.

### Resolving an unposted decision on a retired replacement

A replacement can be retired after a separate-transaction decision and before import. The ordinary preview continues to reject that decision. For [#884](https://github.com/gregwym/offbook/issues/884), select the original with `resolve_confirmed_new: true` on a `recover_source` item. It requires a unique retired binding, an unmatched confirmed decision and the same date and signed amount as the latest eligible original. All existing cancellation, duplicate and ledger checks still apply.

The preview identifies the decision in `confirmed_new_link_id`. After explicit approval, `recover_bank_entries` matches it to the new entry in the same transaction as posting. Clearing the flag alone could leave an unposted draft. The receipt records the affected decision. Approved reversal restores the flag, removes the match and follows the usual archive withdrawal rules. A changed match blocks reversal. Range and automatic imports never resolve decisions. See `TestPlaidRelinkPreservesTheLedger`.

## Correcting an existing bank opening

An incorrect opening can move the history of every following period. A later report may reflect activity absent from the first statement. Computing the opening backward from that report would hide the discrepancy. The owner instead supplies the first period and both signed totals, checks the detail, then approves the exact change. See `TestMCPUnified_OpeningEvidence`.

This extends the [ADR-0023](0023-confirm-reconciliation-differences.md) manual correction exception. It preserves [ADR-0017](0017-event-sourced-quantity.md) ledger quantities and [ADR-0024](0024-first-bank-report.md) first-report behavior. Only an existing system opening linked to a Plaid observation on a checking, savings, credit card or loan account is eligible. No file import or new observation occurs. The first day becomes the opening date. Zero remains implicit and needs the separately granted `withdraw_opening` operation. Grant `revise_opening` separately for nonzero revisions. Require individual owner approval for both and for `undo_correction`.

Keep the approved dates and totals alongside the prior and resulting row values on the [receipt](0026-correction-receipts.md). Bind approval and reversal to the selected opening, its observation, the first report, covered flow versions and linked bank revisions. Reject an older approval after evidence changes. A provider change with no identifiable link to the selected history still requires manual comparison. The statement arithmetic is a consistency check. The owner must verify coverage and authenticity.

## Account actions

Agent Gateway grants tools individually. A generic account editor that could also post a balance, confirm an adjustment or delete the account would combine different permissions. Reuse the owner-scoped account services behind five independent writes. Validate account fields before resolving a new currency in the shared asset catalog. Return only account IDs and any recorded ledger entry. The private fields in [ADR-0003](0003-pii-isolation-table.md) remain web-only.

This extends the [ADR-0023](0023-confirm-reconciliation-differences.md) assistant write exception. Only the first manual observation can establish an opening. After checking related activity, the owner can approve a separate confirmation for the latest checkpoint. Reject a superseded report even when the new amount is identical. These ordinary account writes do not use [correction receipts](0026-correction-receipts.md). An ambiguous result requires reading the current state before requesting another write. See `TestMCPUnified_AccountActions`.

## Direct access during iteration

For the initial rollout, use a single direct Streamable HTTP connection to the existing endpoint. This supersedes the gateway-only setup and mandatory gateway approval in this record and [ADR-0027](0027-ledger-offsets.md) during iteration. It does not change server-side permissions, ledger checks or the private field exclusions. Direct access already works with a unified bearer key. The owner must explicitly issue the unified key. Neither legacy key gains write access.

Anyone assigned to the connection can use all current and future unified tools without a gateway prompt. Verify the client assignments before entering the key. Never upgrade a shared read-only connection implicitly. Revoke the unified key to stop direct access. When per-assistant controls are needed, move the key to the gateway, revoke direct access and review individual tool grants and approvals.

## Daily transaction actions

The owner can record a manual cash flow, edit metadata, revise amounts or dates, soft-delete or split a flow, mark transactions reviewed, bulk-edit and undo a bulk edit. Each action has its own write tool. No ordinary write promises a correction receipt or automatic retry. These actions extend the assistant write exception in [ADR-0023](0023-confirm-reconciliation-differences.md). The legacy keys stay read-only.

Single-row edits, revisions, splits and deletion lock the owner's unpaired flow before reusing the web service. A generic row editor could otherwise revise an opening or remove one side of a trade. Keep those operations on their separate paths. Batch tools reuse the web service's owner filters and version checks for undo. See `TestMCPUnified_EntryActions` and `TestMCPDebugKey_IndependentOwnedRead`.

Transfer confirmation, dismissal and unlinking use the same owner-scoped service as the web app. Each has a separate write tool. A dismissal records a suggestion to skip. Unlink checks the current partner on each update so a stale one-sided link cannot break a different pair. Neither action posts a new amount. See `TestMCPUnified_TransferActions`.

## Supplementing bank originals

For [#873](https://github.com/gregwym/offbook/issues/873), expose `refill_plaid_originals` as an owner-scoped action in the [Unified ledger tool](0029-unified-record-actions.md). A preview reads the available history for one account. Applying the returned digest repeats the read and checks the selection under the ledger lock. This uses the existing Transactions product and does not call refresh. The report and debug keys retain their existing grants. See `TestMCPRefillOriginals` and `TestMCPDebugKey_IndependentOwnedRead`.

A new revision for a description alone could change which evidence a correction uses. Sync and refill compare both payloads without `original_description`. A changed, null or omitted memo leaves the first nonempty text and the correction evidence intact. An exact resend of the current booking also preserves withdrawal and receipt undo previews (`TestMCPRefillOriginals`).

Real amount changes follow the normal update path. Replay orders bank corrections and removals by save time. This preserves a return to a previous amount on the same page and a cancellation on a later page (`TestService_SyncTransactions_PostedAdoptsPendingRow`).

Replacing the full payload could discard the booked version. Keep the original bytes and digest and fill only a missing description on the same source in the [private field store](0003-pii-isolation-table.md). For a unique match without an archive, mark the first source as retrieved later. Exclude those sources from replay and correction evidence. The owner can inspect the text in the web app. MCP keeps its existing field selection.
