# ADR 0057: Local equity plan Account Summary reader

## Status

Accepted. It adds a deterministic PDF extractor ahead of [ADR 0019](0019-ai-assisted-statement-import.md); the preview, validation, commit, duplicate and undo rules of ADR 0019 still apply.

## Context

A stock plan administrator's Account Summary PDF prints Activity tables with Entry Date, Activity, Source, Cash, Number of Shares, Share Price, Book Value and Market Value, grouped under `Stock: …` sections with Opening Value and Closing Value rows. The layout repeats across plans and pages, so a whole statement can be long. Sending every such statement to a paid model is unnecessary when its own text already reconciles.

## Decision

**Read a recognized Account Summary locally.** `ingestion.ReadEquityStatement` reads the text and word coordinates `AnalyzePDF` already extracts. It recognizes the Activity columns by their header positions, reads each `Stock:` section, and accepts the file only when every section adds up exactly: opening shares plus every share movement equals closing shares, and opening cash plus every cash movement equals closing cash. Cash left in a stock section's own column joins the Cash section's opening/closing cash in one account cash total. A release or withdrawal detail block only enriches the matching Activity row; it never adds another row. The Activity table is the sole source of ledger rows.

**Keep the same ledger rules.** A grant release, vest, distribution of shares or cashless employee purchase is a positive share transfer, not income. A purchase or reinvestment with printed cash is a buy; a sale with printed cash is a sell. A cash line that names a symbol, such as a dividend, withholding or fee, is booked to the account's cash asset and keeps the symbol in its description. Stock-to-cash transfers of the same day and amount inside one statement cancel; a cash-section transfer out is a real withdrawal. The same stock in several plans has its holdings summed while its activity rows stay separate. Outstanding/unvested Share Units and options are never positions.

A share transfer without cash is filed under Transfer, whether a statement or a bank reports it, so it is neither income nor spending and nobody has to file it. The owner's rules and earlier choices still come first ([ADR 0047](0047-investment-categories.md)).

**Compare the shares of a day as a total (December 2026).** An Account Summary prints a release for each grant and can print withheld shares on lines of their own, while a bank can report the day as one movement. Comparing line with entry then finds nothing, and the shares count twice. So the lines that one statement prints for a stock on one day are also added up and compared with single movements of a bank: first everything, so that withheld shares count, then only what arrived, then only what left. The same day goes before one that is one or two days apart. A total can also be a single line, such as one release next to withheld shares that the bank leaves out, and then it may be one or two days apart like any other. A total that fits exactly one movement is the same event, and the shares count once, unless the movement fits another day too. An import and a sync use the same comparison, so it does not matter which source comes first:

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

**Give each security one asset.** The `Stock:` label can print a ticker or only a company name. A ticker in parentheses matches a holding by ticker alone. Any other label matches a holding by ticker or by company name. One match is used for the ledger rows and the holding alike, and the owner can change it in the preview. A label without a printed ticker that matches no holding, or several, waits for the owner to give the ticker once, and nothing is saved before that. A symbol made up from the name is never booked: no market prices it, and a later sync would report the same security under its real ticker as a second holding.

**A booked entry keeps its asset.** The source records of earlier imports say which asset a line was booked to. A line of the same file, or one of the same day and share count that names the same security, stays with that entry, and the statement's new rows and closing holding go with it. So a repeated statement adds nothing twice and never splits a holding. A statement that repeats no booked entry matches the current holdings as above. After Undo the preview asks as it did the first time. No stored format changes. Imports from CSV files and from the AI reader do not use this step.

**Carry the statement's unvested split.** A `Summary of Share Units (RSU)` table sums its grant `Share Units Outstanding` values into one unvested quantity for the statement's single holding, dated the period end; the statement's holding total is the vested quantity. A printed zero is recorded as zero, while an absent table writes no evidence. Options are noted in the preview and never counted. The values are stored on commit as statement-sourced vesting evidence (ADR 0056), never added to positions or ledger rows; each period end keeps its own evidence row even when the numbers repeat, and undo removes the evidence this import wrote unless another standing import still shares it. A preview whose account total exceeds the statement's holding by exactly the outstanding quantity describes those units as unvested instead of showing a difference.

**Read other printed layouts, with the same check (December 2026).** Statements of the same kind differ in how they are printed. The reader now accepts column headings on one line or wrapped over several, missing Source, price, book or market columns, other date forms, dates and names broken over lines, sections that continue on the next page or list the newest line first, sections without activity, and a section whose opening is not printed, which then starts at zero. A date that could be day or month first is settled by the other dates of the file. None of this loosens the check: every section still has to add up exactly from opening to closing in shares and in cash, and holdings that only have an opening and a closing must agree with their printed market value. A statement without any opening and closing, such as a list of releases, cannot be checked and is not read here. The layouts come from public samples with invented data; one that none of them shows can still fail.

**Name the step that failed, then ask (December 2026).** This replaces the silent fallback to AI. For another kind of document the reader still reports nothing, and the AI path runs with its own consent. For an equity plan statement it cannot read, it reports a step: no Activity table, unknown columns, ambiguous dates, an odd line, no closing value, shares or cash that do not add up, or cash in several currencies. With it come the number of the section and the page, and never any text of the statement. The attempt is kept as a failed import with that reason. Nothing is sent until the owner chooses AI for it (`read_with_ai`). Offbook does not keep the file, so after closing the window the owner chooses it again.

When recognized, the service stages the deterministic result as a local job without an AI connection, consent or model call; an earlier unconfirmed AI preview of the same document is retired rather than resumed.

**General activity aliases.** `WithActivity` also treats release/vest/distribution as transfers, purchase/bought/reinvest as buys and sale/sold/sell as sells, and accepts a named-symbol cash line only when it is not a buy, sell, reward or report.

See `TestEquityStatement*`, including `TestEquityStatementLayouts`, `TestEquityStatementProblems` and `TestEquityStatementTotals`, `TestSyncItem_ShareTotals*`, `TestSyncItem_SharesThatFitTwoDays`, `TestActivityEvidence_ShareChoiceCanChange`, `TestActivityEvidence_ChangedLineLeavesItsTotal`, `TestMatchShareTotals_EveryReport`, `TestStatementVestingEvidence`, `TestEquityStatementReadsUnvestedShareUnits` and `TestWithActivity*` in `internal/service` and `internal/service/ingestion`.
