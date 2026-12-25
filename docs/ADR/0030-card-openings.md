# ADR-0030: Card openings and owner-confirmed statements

Accepted for #869. Replaces the first opening and historical fill rules in [ADR-0023](0023-confirm-reconciliation-differences.md) and the wait in [ADR-0024](0024-first-bank-report.md) for combined Plaid credit card imports. Extends [ADR-0028](0028-linked-card-statements.md) for closed statements. Live reports remain ineligible for adjustment.

[ADR 0051](0051-statements-settle-balances.md) replaces the choice under “Owner confirmation”. The owner still confirms the cutoff.

## Why

A revolving card can have pending activity throughout the month. Waiting for every charge to clear leaves the owner looking at a sum of imported activity for an indefinite time. Simply lifting the wait counts older transactions twice when the first report already includes them. Replacing the opening on every new report can hide a missing payment.

## Decision

Use the first current balance returned alongside a successful import, including on a previously unanchored card. Convert debt to a negative quantity and subtract posted activity through the report's UTC day. Record that opening, including zero, against the original observation. Discovery with transaction access still waits for combined sync. An explicitly unready feed with no activity supplies no usable import. A missing current balance cannot anchor a ledger.

Show posted, signed pending and the ledger including pending alongside the dated bank figure. Before there is a basis for the opening, show the balance as unknown. The issuer may already include pending charges. Its current figure is independent of statement history.

For newly inserted posted history dated before the first report day, subtract the signed amount once from the original system opening and extend the date as needed. A pending reference alone does not mean a local entry was replaced. If the first attempt to book a settlement failed, a correction under the posted ID reuses the original local hold even if the bank already removed it. Exclude actual settlements of existing pending entries, retries, removals and later reports. If a matching first Plaid report left no opening in an older version, the original opening was implicitly zero. Create its row against that first report only when eligible history arrives.

Protect explicit corrections, withdrawn openings, adjustments and imported statements. An owner-confirmed match records a cutoff without editing the opening. Offset only entries strictly earlier than both the first report and every such close, keeping the matched total and receipt intact. A date cannot prove which entries the bank included. Same-day entries remain in the ledger for review, and an issuer that omits earlier postings can still leave a visible difference.

## Owner confirmation

In Reconciliation the owner checks a statement date, signed closing balance and which posted closing-day entries are included. A saved import may supply the date and amount. A live report cannot populate this form. Preview against posted entries only. The owner confirms the cutoff and chooses one action.

- Correct the opening by the difference. This changes historical balances from the beginning.
- Keep the opening and record one acknowledged adjustment dated to the close.
- If the difference is zero, save the match without a journal change.

Recheck the owner, locked ledger, preview and prior confirmation before saving. Store the chosen action, excluded closing-day IDs, previous opening and pre-action ledger with the dated statement observation. Refresh the position in the same transaction. Keep current bank provenance separate. No extra provider call, assistant grant, opening status or historical migration is required.

## Evidence and recovery

See `TestService_SyncItem_OpeningFollowsImportedHistory`, `TestService_SyncItem_FirstBankReport`, `TestCardOpening_ExistingMissingReportAndDecision`, `TestCardOpening_LateHistory`, `TestCardOpening_CorrectedSettlement`, `TestReconciliationOwnerConfirmation` and the account and reconciliation page tests. Migration 65 adds only a nullable statement receipt. Restoring the previous images stops new actions. Retain the column and all owner decisions.

[ADR 0032](0032-activity-evidence.md) supersedes this decision for extending an opening with earlier, covered activity.
