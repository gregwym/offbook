# ADR 0057: Stock plan statements

## Status

Accepted, rewritten in December 2026. It adds to the AI reading of [ADR 0019](0019-ai-assisted-statement-import.md). Two earlier designs are gone: a reader for one printed layout, and code that paired the lines of different tables. Both held only for the statements they were written for.

## Context

A stock plan statement tells one event in several places: a list of releases, a page with the gross, withheld and sold shares, and a table of activity that often shows only what was kept. Many lines name the company and not its ticker.

## Decision

**The AI decides what an event is.** Every request carries the whole file, also when a long statement is read in parts. General rules ask for each event once, for shares in, withheld and sold as rows of their own, and for a ticker on every row. No rule names an institution, a company or a layout.

**Code checks what is true of every statement.** For each asset and for the cash, the opening plus all rows has to be the closing. The preview says which ones add up, which one differs and by how much, and which cannot be checked. Each row is also compared with the printed text, even when all totals fit: what the row says has to stand together on its page or elsewhere in the file. For money that is the day, the amount and a word of the description. For shares it is the day with the units, and the amount with the units on that day or on the posted day of the row. A printed reference belongs to them. What is not printed is named, one notice for each reason with the lines it holds for. Code never pairs, changes or drops a row. Neither notice stops the import.

**One asset for each security.** A printed ticker is used as it is. A company name takes the ticker printed with the same statement's holding, then the account's own holding of that name. If none or several fit, the owner gives the ticker once. A symbol is never made up from a name. A line that was booked before keeps its asset.

**The usual ledger rules hold.** A release is a transfer and not income ([ADR 0047](0047-investment-categories.md)). A printed opening that explains the ledger moves the account's opening back without a question. Unvested units are kept as evidence for the closing date ([ADR 0056](0056-vesting-evidence.md)) and never as a holding.

**A bank can report a day as one movement.** The share lines of one statement and day are therefore also compared as a total: all of them, then what arrived, then what left. A total that fits exactly one movement within two days is the same event, whichever source came first ([ADR 0049](0049-source-records.md)). If more than one fits, the owner chooses and nothing is booked before that. An undo keeps what the bank reports too.

## Known limits

- The check cannot see a sale that is missing together with its money when that money left on the same day.
- When a file prints only the gross amount of a trade, its text shows the date and the units; the preview says that the amount is not printed.
- A security that was sold out before the bank first reported it has no opening in the ledger, so the preview shows its sold units as a difference.
- Offbook does not search for a selection of lines that happens to add up. When a bank splits one line into several movements, both count and the preview shows the difference.
- When all lines of a day are matched, a further movement a day or two later is booked although it could be one of them.
- A matched line waits for the owner again when a total arrives that could include it. A waiting bank record keeps waiting after an import is undone.
- Choosing a file again opens its waiting preview. To have it read again, discard the preview first.

See `TestReadStatement_*`, `TestCheckAssets`, `TestRowsAreLookedUpInTheWholeFile`, `TestStatementMeetsTheBank`, `TestEquityStatement*`, `TestSyncItem_ShareTotal*`, `TestActivityEvidence_ShareChoiceCanChange` and `acceptance/transactions/equity-statement.spec.ts`.
