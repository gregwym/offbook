# ADR 0057: Local equity plan Account Summary reader

## Status

Accepted. It adds a deterministic PDF extractor ahead of [ADR 0019](0019-ai-assisted-statement-import.md); the preview, validation, commit, duplicate and undo rules of ADR 0019 still apply.

## Context

A stock plan administrator's Account Summary PDF prints Activity tables with Entry Date, Activity, Source, Cash, Number of Shares, Share Price, Book Value and Market Value, grouped under `Stock: …` sections with Opening Value and Closing Value rows. The layout repeats across plans and pages, so a whole statement can be long. Sending every such statement to a paid model is unnecessary when its own text already reconciles.

## Decision

**Read a recognized Account Summary locally.** `ingestion.ReadEquityStatement` reads the text and word coordinates `AnalyzePDF` already extracts. It recognizes the Activity columns by their header positions, reads each `Stock:` section, and accepts the file only when every section adds up exactly: opening shares plus every share movement equals closing shares, and opening cash plus every cash movement equals closing cash. Cash left in a stock section's own column joins the Cash section's opening/closing cash in one account cash total. A release or withdrawal detail block only enriches the matching Activity row; it never adds another row. The Activity table is the sole source of ledger rows.

**Keep the same ledger rules.** A grant release, vest, distribution of shares or cashless employee purchase is a positive share transfer, not income. A purchase or reinvestment with printed cash is a buy; a sale with printed cash is a sell. A cash line that names a symbol, such as a dividend, withholding or fee, is booked to the account's cash asset and keeps the symbol in its description. Stock-to-cash transfers of the same day and amount inside one statement cancel; a cash-section transfer out is a real withdrawal. The same stock in several plans has its holdings summed while its activity rows stay separate. Outstanding/unvested Share Units and options are never positions.

**Give each security one asset.** The `Stock:` label can print a ticker or only a company name. A ticker in parentheses matches a holding by ticker alone. Any other label matches a holding by ticker or by company name. One match is used for the ledger rows and the holding alike, and the owner can change it in the preview. A label without a printed ticker that matches no holding, or several, waits for the owner to give the ticker once, and nothing is saved before that. A symbol made up from the name is never booked: no market prices it, and a later sync would report the same security under its real ticker as a second holding.

**A booked entry keeps its asset.** The source records of earlier imports say which asset a line was booked to. A line of the same file, or one of the same day and share count that names the same security, stays with that entry, and the statement's new rows and closing holding go with it. So a repeated statement adds nothing twice and never splits a holding. A statement that repeats no booked entry matches the current holdings as above. After Undo the preview asks as it did the first time. No stored format changes. Imports from CSV files and from the AI reader do not use this step.

**Carry the statement's unvested split.** A `Summary of Share Units (RSU)` table sums its grant `Share Units Outstanding` values into one unvested quantity for the statement's single holding, dated the period end; the statement's holding total is the vested quantity. A printed zero is recorded as zero, while an absent table writes no evidence. Options are noted in the preview and never counted. The values are stored on commit as statement-sourced vesting evidence (ADR 0056), never added to positions or ledger rows; each period end keeps its own evidence row even when the numbers repeat, and undo removes the evidence this import wrote unless another standing import still shares it. A preview whose account total exceeds the statement's holding by exactly the outstanding quantity describes those units as unvested instead of showing a difference.

**Fall back silently.** If the layout is different, the PDF cannot be read locally, or any section does not reconcile, `ReadEquityStatement` returns `ok = false` without an error and without writing anything. The existing AI extraction path and its consent flow then run unchanged. When recognized, the service stages the deterministic result as a local job without an AI connection, consent or model call; an earlier unconfirmed AI preview of the same document is retired rather than resumed.

**General activity aliases.** `WithActivity` also treats release/vest/distribution as transfers, purchase/bought/reinvest as buys and sale/sold/sell as sells, and accepts a named-symbol cash line only when it is not a buy, sell, reward or report.

See `TestEquityStatement*`, `TestStatementVestingEvidence`, `TestEquityStatementReadsUnvestedShareUnits` and `TestWithActivity*` in `internal/service` and `internal/service/ingestion`.
