# ADR 0057: Stock plan statements

## Status

Accepted, rewritten in December 2026. It adds to the AI reading of [ADR 0019](0019-ai-assisted-statement-import.md). Two earlier designs are gone: a reader for one printed layout, and code that paired the lines of different tables. Both held only for the statements they were written for.

## Context

A stock plan statement tells one event in several places: a list of releases, a page with the gross, withheld and sold shares, and a table of activity that often shows only what was kept. Many lines name the company and not its ticker, some only with the first word of its name. Shares that were sold to cover tax can be printed without their money.

## Decision

**The AI decides what an event is.** Every request carries the whole file, also when a long statement is read in parts. General rules ask for each event once, for shares in, withheld and sold as rows of their own, and for a ticker on every row. No rule names an institution, a company or a layout.

**Code checks what is true of every statement.** For each asset and for the cash, the opening plus all rows has to be the closing. The preview says which ones add up, which one differs and by how much, and which cannot be checked. Rows of money are also compared with their own page, as on every statement, also when all totals fit. Rows with units are not: finding out which printed lines tell the same event would again be a rule about layouts. No notice stops the import.

**The AI also says which rows tell one event twice.** The parts of a long statement are read side by side, so two of them can list the same event. One more request then shows the AI the whole file with all rows and asks which row repeats which. It is always sent, because the rows of units that came and left on one day add up to nothing and no total shows them. Code looks for no repeats itself. It leaves a named row out only when the row that stays has the same asset, units and money and comes from another page. One reader listed all rows of a page and saw them together, so two like rows of one page are two events. The preview names every row that was left out. If the request fails, all rows stay and the preview says so. The other rows keep their line numbers and references either way, because these identify a line that was booked before.

**What repeats what is saved with the statement.** A row that was left out counts for nothing. When the row that stays has an entry, saving also keeps the other one as a source record behind that entry ([ADR 0049](0049-source-records.md)), with the reason `repeated_line`. So the same file read again finds every line, also when the lines cannot be compared that time. Such a record is no evidence of its own: no total of a day counts it, it follows its line when the owner chooses another entry, and an undo takes both back.

**A sale without money moves units only.** When the statement prints units that were sold and no money for them, the row is booked like units that were withheld: a transfer without cash. The preview names these lines. A CSV file and an entry by hand still need the money of a sale.

**One asset for each security.** A printed ticker is used as it is. A company name takes the ticker printed with the same statement's holding, then the account's own holding of that name, then the one holding whose name starts with all the words that are printed. If none or several fit, the owner gives the ticker once. A symbol is never made up from a name. A line that was booked before keeps its asset.

**The usual ledger rules hold.** A release is a transfer and not income ([ADR 0047](0047-investment-categories.md)). A printed opening that explains the ledger moves the account's opening back without a question. Unvested units are kept as evidence for the closing date ([ADR 0056](0056-vesting-evidence.md)) and never as a holding.

**A bank can report a day as one movement.** The share lines of one statement and day are therefore also compared as a total: all of them, then what arrived, then what left. A total that fits exactly one movement within two days is the same event, whichever source came first ([ADR 0049](0049-source-records.md)). If more than one fits, the owner chooses and nothing is booked before that. An undo keeps what the bank reports too.

## Known limits

- Code cannot tell that two events of the same asset, units and money are not one when the AI says that they are and the statement prints them on two pages, not even when their numbers or days differ. A payment printed again can have another number or day, so that is no proof. The preview names the row that was left out, and the totals differ unless other rows make up for it.
- A repeat that the AI does not name stays, and so does one on the same page as the row it repeats. The totals show it only when its rows do not add up to nothing.
- A repeat of a row that has no entry yet, because it waits for the owner's answer, is not saved. If the same file is then read again and the rows cannot be compared, it shows as a line that is not booked yet, below the notice that says so.
- The AI can read the same file differently the second time. A line whose content differs from the booked one shows an error and is not booked again. This was so before.
- The check cannot see a sale that is missing together with its money when that money left on the same day.
- Two trades that have each other's date, units or amount are not noticed while the totals stay the same.
- Money whose day, amount and description are not on one line gets a notice, also when it was read correctly.
- A security that was sold out before the bank first reported it has no opening in the ledger, so the preview shows its sold units as a difference.
- Offbook does not search for a selection of lines that happens to add up. When a bank splits one line into several movements, both count and the preview shows the difference.
- When all lines of a day are matched, a further movement a day or two later is booked although it could be one of them.
- A matched line waits for the owner again when a total arrives that could include it. A waiting bank record keeps waiting after an import is undone.
- Choosing a file again opens its waiting preview. To have it read again, discard the preview first.

See `TestReadStatement_*`, `TestCheckAssets`, `TestStatementMeetsTheBank`, `TestEquityStatement*`, `TestSyncItem_ShareTotal*`, `TestActivityEvidence_ShareChoiceCanChange` and `acceptance/transactions/equity-statement.spec.ts`.
