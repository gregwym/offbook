# ADR 0057: Stock plan statements

## Status

Accepted. It adds rules for stock plan statements to the AI reading of [ADR 0019](0019-ai-assisted-statement-import.md); the preview, validation, commit, duplicate and undo rules of ADR 0019 still apply.

Until December 2026 this record described a reader that recognized one printed layout without AI. It is gone. A statement in another layout failed, and the owner then had to agree to AI in a second step.

## Context

A stock plan statement tells one event several times. A release can stand in a list of releases, on a page of details with the gross, withheld and sold shares, and in an activity table that often shows only what was kept. A sale stands in the activity table and in the details of a withdrawal. Dates differ too: an activity table prints the posting day, some days after the event. The lines often name the company and not its ticker, which is printed once, next to the holding.

A long statement is read in parts ([ADR 0019, section 9](0019-ai-assisted-statement-import.md#9-a-long-statement-is-read-in-parts-december-2026)). No part sees all tables, so a model cannot be asked to list each event once.

## Decision

**The model reports lines, the code decides events (December 2026).** For every printed line about shares the model gives the kind of table (activity, list or details), the security and the printed figures. It never combines lines, leaves one out as repeated, or computes a figure. `Extraction.MergeShares` then decides over the whole statement which lines are the same event, so where a part ends makes no difference. No rule knows an institution, a company or a page.

- **Same event.** Lines with the same ID are one event. Two different IDs are always two events, for a release, a sale or a purchase, also on one day with equal shares and price. Two lines of one table are never the same event. When one of two lines has no ID, they are the same event only if the shares fit, the dates are at most seven days apart, and neither line fits anything else.
- **No guessing.** A line that fits more than one other line is joined with none of them, and a notice says so. If an activity table lists the shares, that table is booked as it stands. If there is none, the line is booked on its own.
- **Money of a sale.** A sale takes the money of its own line or of the withdrawal that tells the same sale. The money in the details of a release belongs to the shares sold at that release only. A sale without printed money is booked without. The table of cash can list the same money: it is the same only when every amount that the sale prints is there, and none of these lines fits anything else. Otherwise all lines of cash are booked as they stand.
- **What it books.** A release with details is up to three entries on the day of the release: the gross shares in, the withheld shares out, and the sold shares out with their money. Together they are the shares that were kept. Without details the shares that are printed are one entry. When the figures of a release contradict each other, what the activity table shows is booked and a notice gives the figures.
- **What is not counted.** An activity table that prints an opening and a closing lists everything that moved, except a release of which nothing was kept. A sale or purchase that such a table lacks is not booked, and a notice says so.
- **Ticker.** A line without a ticker takes the one that the same statement prints with the holding of that name, or with the only holding that closes at the same number of shares. If there is none, the account's own holdings decide as described under "Give each security one asset".

**Check every table.** For each activity table, the opening plus all changes has to be the closing. The tables of one security together have to be its holding, for example shares from releases and shares from a purchase plan. The cash is compared in the same way. The preview says that this adds up only when all of it does. Otherwise it names the table and the number of shares that differ. A difference never stops the import, like any other notice about a file.

**One click.** A stock plan statement is a PDF like any other: the owner sees where it goes, clicks once, and the AI reads it. Without a connected AI the window says to connect one in Settings first, or to import a CSV file.

**A waiting preview stays.** Choosing a file again whose preview waits opens that preview, whatever version read it, and nothing is sent. To have the file read again, the owner discards the preview first.

**Keep the same ledger rules.** A grant release, vest, distribution of shares or cashless employee purchase is a positive share transfer, not income. A purchase or reinvestment with printed cash is a buy; a sale with printed cash is a sell. A cash line that names a security, such as a dividend, withholding or fee, is booked to the account's cash asset. When the table of a security hands cash to the table of cash, both lines are booked, one out and one in, so the balance does not change and a fee or deposit of the same amount is never lost. Outstanding or unvested share units and options are never positions.

A share transfer without cash is filed under Transfer, whether a statement or a bank reports it, so it is neither income nor spending and nobody has to file it. The owner's rules and earlier choices still come first ([ADR 0047](0047-investment-categories.md)).

**A statement's own opening covers older entries.** When a statement prints an opening from before the account's first entry and a closing, and its lines explain everything between them, the opening moves back without a question. The owner is asked to verify the period only when they do not.

**Compare the shares of a day as a total (December 2026).** A statement has a release for each grant and the withheld shares as entries of their own, while a bank can report the day as one movement, for example the gross. Comparing line with entry then finds nothing, and the shares count twice. So the lines that one statement prints for a stock on one day are also added up and compared with single movements of a bank: first everything, so that withheld shares count, then only what arrived, then only what left. The same day goes before one that is one or two days apart. A total can also be a single line, such as one release next to withheld shares that the bank leaves out, and then it may be one or two days apart like any other. A total that fits exactly one movement is the same event, and the shares count once, unless the movement fits another day too. An import and a sync use the same comparison, so it does not matter which source comes first:

- *The bank came first.* The lines keep their originals behind the bank's entry and book nothing.
- *The statement came first.* The bank's record lists the entries of the lines ([ADR 0049](0049-source-records.md)) and books nothing. When the bank withdraws it, the entries stay, because the statement still shows them.

One line can equal another movement by chance: releases of 10, 6 and 4 against a bank's 20 and another 4. Pairing the 4 first would leave 16 against 20, and both would count. So a day is compared as a whole unless each of its lines pairs with a movement of its own. A line that an earlier sync or import already paired with the 4 is freed again when the 20 arrives, and the ledger shows 24.

**Ask when the match is not certain.** Counting shares twice without a word is the one result to avoid. A question costs a choice, and matching every case is not a goal. So the comparison settles by itself only two cases: a day whose lines all pair with movements of the same day, and a total or line that fits one movement, while that movement fits one day of the statements within two days. If it fits two days, such as releases of 10 and 6 next to one of 16 on the following day, the owner chooses.

Whatever is not settled but still fits something within two days waits, and nothing is booked for it. If the statement came first, the bank's record waits. If the bank came first, the lines wait. What fits nothing is booked as before. Each waiting record is a question of its own, in the preview or later in the evidence of the account, and an answer never decides another record. Only the lines of one total are chosen together. The choices include matches one or two days apart, and a matched record offers them again so that a wrong choice can change. If one line of a total is changed to another entry, the other lines no longer add up to it, so they wait again. The closed evidence card of the reconciliation page says how many records wait.

Working out all records of a week again whenever one arrives would ask less often. It was tried and left out: it has to release and delete entries that are booked already, and it needs a mark for what the owner chose. Vesting days are usually months apart, so there is little to gain.

Known limits:

- A day whose lines all pair on that day is settled, although one more movement a day or two later could be one of them. That movement is compared with what is left, and booked if it fits none of it, so those shares can count twice.
- A match by an earlier sync or by the owner goes back to a question if a total arrives that could include the line.
- After an import is undone, a waiting bank record keeps waiting until the owner chooses.
- Offbook never searches for a selection of lines that happens to add up. If a bank reports one line in several movements, both are booked, and the holding in the preview shows by how much the ledger exceeds the statement.
- This covers stock that moves without cash, never cash or trades.

When an import is undone, entries that a bank reports too stay. The opening that comes back is lowered by them, because it already held those shares.

**Give each security one asset.** A statement can print a ticker or only a company name. A printed ticker is used as it is. A name that comes without one matches a holding of the account by ticker or by company name. One match is used for the ledger rows and the holding alike, and the owner can change it in the preview. A name that matches no holding, or several, waits for the owner to give the ticker once for the whole file, and nothing is saved before that. A symbol made up from the name is never booked: no market prices it, and a later sync would report the same security under its real ticker as a second holding.

**A booked entry keeps its asset.** The source records of earlier imports say which asset a line was booked to. A line of the same file, or one of the same day and share count that names the same security, stays with that entry, and the statement's new rows and closing holding go with it. So a repeated statement adds nothing twice and never splits a holding. A statement that repeats no booked entry matches the current holdings as above. After Undo the preview asks as it did the first time. No stored format changes. Imports from CSV files do not use this step.

**Carry the statement's unvested split.** The outstanding share units that the statement prints for a security are its unvested quantity, dated the statement date; the statement's holding is the vested quantity. A printed zero is recorded as zero, while a statement that prints none writes no evidence. The values are stored on commit as statement-sourced vesting evidence (ADR 0056), never added to positions or ledger rows; each period end keeps its own evidence row even when the numbers repeat, and undo removes the evidence this import wrote unless another standing import still shares it. A preview whose account total exceeds the statement's holding by exactly the outstanding quantity describes those units as unvested instead of showing a difference.

**General activity aliases.** `WithActivity` also treats release/vest/distribution as transfers, purchase/bought/reinvest as buys and sale/sold/sell as sells, and accepts a named-symbol cash line only when it is not a buy, sell, reward or report.

See `TestReadStatement_StockPlanEventsCountOnce`, `TestReadStatement_CashOfAStockTable` and `TestMergeShares*` for reading, `TestPlanStatementMeetsTheBank` for a 30-page statement next to a bank in either order, and `TestEquityStatement*`, `TestSyncItem_ShareTotals*`, `TestSyncItem_SharesThatFitTwoDays`, `TestActivityEvidence_ShareChoiceCanChange`, `TestActivityEvidence_ChangedLineLeavesItsTotal`, `TestMatchShareTotals_EveryReport`, `TestStatementVestingEvidence` and `TestWithActivity*`. The browser journeys are in `acceptance/transactions/equity-statement.spec.ts`.
