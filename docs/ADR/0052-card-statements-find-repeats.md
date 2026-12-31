# ADR 0052: A card statement finds what the bank sent twice

## Status

Accepted for [#863](https://github.com/gregwym/offbook/issues/863). It builds on [ADR 0051](0051-statements-settle-balances.md), adds a comparison in the other direction to [ADR 0032](0032-activity-evidence.md), and keeps the rule of [ADR 0028](0028-linked-card-statements.md) that a live card balance proves nothing.

## Context

A card can report one purchase twice through Plaid: once on the day it was authorized and once on the day it was posted. Both records have an ID of their own, neither is pending, and nothing links them. They look like two purchases of the same amount, which also happen. The ledger then owes more than the bank says, and nothing in the feed tells which entries are wrong.

The issuer's statement does tell. Offbook already compared each statement line with the ledger. It did not ask the opposite question: which entries does the statement leave out?

## Decision

**The preview of a card statement lists the entries it leaves out.** This needs a credit card account and a file with a closing balance. Entries that repeat a line, with the same amount and a matching merchant name at most ten days apart, are selected as a group. The name comparison keeps short words and ignores case and punctuation. All words must agree in order, allowing a trailing store number on one side. Names without any letters cannot trigger a suggestion. The owner confirms them together with the import. An entry without such a line is listed and not selected.

**Deposit statements compare the same way.** A checking or savings statement whose own lines add up to its printed opening and closing covers every day of its period, including the first. The statement decides the entries: any ledger flow in days already covered by statements and not listed is selected unless it falls in the last ten days before the closing, where it is only listed for the next statement. An entry the statement cannot prove (no printed opening and closing, or its lines do not add up) is listed and not selected. CSV flows are compared too: a CSV record does not count as a statement listing them. A matched entry keeps its category, merchant and tags, and one line matches one entry.

**Nothing is selected without proof.** The lines have to add up to the figures the statement prints. A CSV has no such figures, so its list starts unselected. A file without this proof also does not count as the statement next to another one.

**A line can find an entry of another day.** The statement and the bank can date one purchase differently, up to ten days. The same amount is required, one entry per line. The closest name goes first and the closest day second, so another shop's entry of the same day and amount does not take the line. Between different days the names have to agree, unless complete statements cover the entry's day and the ten days after it.

**The next statement can still list an entry.** One in the last ten days of what the statements cover is shown and not selected, and the next statement decides. The statements give the same result in any order.

**The decision belongs to the import.** Its receipt keeps the period, the entries left out and the ones the owner chose to keep. The entries stay in the table as deleted (`deleted_by = 'statement'`), as adjustments do in ADR 0051, with their bank records. After every import and undo the receipts that stand are applied again:

- Undoing the import brings the entries back. If another import that made an entry is undone after a statement left it out, its removal becomes that import's undo and stays when the statement is undone, unless the owner changed it or another source still lists it.
- A later statement that lists an entry brings it back.
- An entry the owner kept is not suggested again.
- A bank sync that sends the record again files it with the entry and changes nothing, also through a new connection to the bank. If the bank withdraws the record, undo no longer brings the entry back.

**A difference without a statement waits.** The account, the reconciliation page and MCP show the same `open_difference` for a linked card: the newest bank balance less the ledger. It says that the statement is awaited. It is not counted as something to fix and offers no adjustment.

## Alternatives

- *Drop a second record of the same amount within some days.* This removes real purchases, and a wrong guess is silent.
- *Match by the difference in the balance.* Several sets of entries can add up to it, and pending activity moves it every day.
- *Ask about each pair.* The statement already has the answer.
- *Delete the entries for good.* The next sync would book them again, and undo would have nothing to bring back.

## Consequences

Other accounts and lists without a closing balance are imported as before. Until a statement is imported a repeated purchase still counts.

See `internal/service/statement_review_test.go`, `internal/service/plaid/statement_left_out_test.go`, `internal/router/card_statement_relink_test.go`, `internal/mcptools/card_statement_test.go` and `acceptance/transactions/card-statement.spec.ts`.
