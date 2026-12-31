# ADR 0051: Statements settle the balance

## Status

Accepted. For bank, card and loan accounts it replaces the owner's part in [ADR 0023](0023-confirm-reconciliation-differences.md) for differences with a statement, the choice between an opening and an adjustment in [ADR 0030](0030-card-openings.md), and the opening evidence and the order of undoing in [ADR 0032](0032-activity-evidence.md). It keeps the ledger of [ADR 0017](0017-event-sourced-quantity.md), and live bank figures still need the owner. Investment accounts keep their earlier rules. [ADR 0052](0052-card-statements-find-repeats.md) uses a card statement to find entries that the bank sent twice.

## Context

A statement says what an account held at the end of a day. Offbook compared that figure with the ledger and left the difference to the owner. For an account whose bank Plaid cannot read, that meant a file with correct balances and an account without one. The result also depended on the order of the files: an older statement needed proof before it could move the opening, and only the newest import could be undone.

A CSV export often shows the balance after each line. It was read past.

## Decision

**The opening and the adjustments follow from the statements and the entries.** They are worked out again after every change to either, so the order of arrival does not matter. The opening is what the account held before its first entry. Between two statements in a row there is one adjustment, dated to the later one, or none when the entries explain the change. After the last statement the entries count.

**A printed opening pins the day before its period.** When a deposit account statement prints both its opening and closing and its rows add up to the change, the balance at the close of the day before its period starts matches that printed opening. When it is the earliest balance basis, the account opening is that figure less the entries before that day, so earlier entries are not counted twice. A closing the entries do not explain, or another balance basis that contradicts the printed opening, stays visible as a difference (the printed balance against the ledger on its day, with any days no statement covers), in the preview and again on the reconciliation page and MCP reconciliation. An adjustment keeps the current balance at the latest reported figure; it never raises the opening to hide the difference. Statements that print no opening keep the earlier rule. An opening the owner confirmed on a deposit account only changes when a statement prints its own, and undoing that statement restores the confirmed figure; each import keeps its own printed opening, so undoing one leaves another statement of the same period.

**One balance per day counts.** What the owner confirmed for a card comes first, then a statement before an export, then the file that shows more entries, then the newer one.

**An entry can be on its way.** One that a statement does not list, dated in its last ten days, may belong to the next statement. Both readings are tried and the one with fewer adjustments is used. If that does not decide it, the entry waits only when a file that goes on after the close shows it. Otherwise it counts, and the balance is the one on the statement.

**An export states a balance too.** The last balance of a CSV is its closing balance. The column is found by its heading, or by its numbers when every line follows from another one. A file without headings is read the same way. The same arithmetic tells the direction of the file and whether the figure is money held or owed.

**What was known before stays.** The first import notes the balance that the bank or the owner reported (`balance_anchors`). It counts as the starting point before the first statement, and as the latest figure after the last one. A linked card's live figure proves nothing ([ADR 0028](0028-linked-card-statements.md)), so there it counts only where no statement reaches. Undoing every file brings that balance back.

**The preview shows all of it**: the balance before and after, the opening and each adjustment that is added, changed or removed. There is nothing to choose.

**What the owner confirmed is set aside, not lost.** An adjustment confirmed before, inside a period that a statement now closes, stays when it is the one the period needs. Otherwise it gives way. It is kept as a deleted entry (`deleted_by = 'statement'`) and counts again when it fits or the statement goes.

## Alternatives

- *Ask about each difference.* The answer is always the same: the statement is right.
- *Fix the opening at the first statement and adjust from there.* An older file then has to be proven against it, and two orders give two ledgers.
- *Adjust once at the end.* One entry hides which month is incomplete.

## Consequences

Filling in a missing entry makes the adjustment of its period smaller or removes it. An adjustment that the owner deletes comes back while the statement stands; deleting the balance report removes both. Adjustments still count in net worth and not in income or spending.

Statements recorded by an earlier version settle at the first start. An account without a statement keeps its ledger as it is. Balances in a CSV that was imported before this version were not saved; importing the same file again adds the balance and no second copy of its lines.

See `internal/service/balance_settlement_test.go`, `internal/service/statement_balance_test.go`, `internal/service/ingestion/running_balance_test.go` and `acceptance/transactions/statement-balances.spec.ts`.
