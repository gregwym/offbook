# ADR 0032 · Multiple sources for a ledger entry

Accepted for [#897](https://github.com/gregwym/offbook/issues/897). Bank records and file lines are now in one table ([ADR 0049](0049-source-records.md)).

[ADR 0051](0051-statements-settle-balances.md) replaces the evidence for an opening and the order of undoing in bank, card and loan accounts. [ADR 0052](0052-card-statements-find-repeats.md) adds the entries that a card statement does not list.

## Context

One payment can appear in a manual entry, a Plaid update and several documents. Two purchases can have the same day, merchant and signed amount. A balance can include history that the feed does not supply. Making a feed authoritative or deduplicating by amount and date loses evidence and sometimes loses a purchase. Reversing every posting created by an import also removes entries another source supports.

## Decision

Keep the existing ledger. Identify an occurrence within its account by the native provider identity or a document digest and line. Keep source versions, original extracted fields, the current link and retired choices. Use a digest scoped to the owner and account to find a shared transaction ID. Conflicting details stay unposted. A known identity can replay. Show likely overlaps to the owner. Independent occurrences within a document need separate matches. Unresolved evidence can stay unposted. Keep the provider archive for ordinary feed entries. Preserve the existing consent and staging step for document extraction.

The existing preview compares signed units per account and asset. An explicitly dated report supplies evidence. A position, total or valuation alone creates no movement. Entries from before the report behind an automatic opening come out of that opening: it goes down by their signed net, and starts no later than the first of them ([below](#importing-activity-the-bank-does-not-give-2026-12-27)). An entry the owner marks as missing changes later balances. Do not infer complete history from the earliest visible date.

For a confirmed opening require dated evidence, or a verified complete posted interval and dated close. Apply original closing-day exclusions and compare each affected close in order. Only revise an adjustment the owner identifies as related when its original purpose and previous close can be reproduced. Its replacement equals the report less the proposed ledger without that adjustment. Allow only a reduction toward zero. A reversal of sign or an increased adjustment leaves the group unresolved. Zero retains the row and original receipt. Leave ambiguous groups for review. Keep independent corrections and show residual differences.

Store changes, original coverage and reversals in the import receipt. Recheck the preview under the existing ledger lock before applying the group in one database transaction. Removing a document withdraws only its support. Preserve edited, paired or independently supported activity. Recompute coverage from remaining entries and refuse to overwrite a later decision. Imports without a reliable receipt remain in history.

A historical symbol can be attributed to a current holding within one account. Count its units only in the comparison. Keep the historical asset and original events intact. Use the current holding once in current valuation. Do not turn missing quantities into zero or staking rewards into cash.

## Amendment (#717)

Within one account, a cross-source cash flow occurrence links automatically to a ledger row with the same signed amount, the same day on either `transaction_date` or `posted_date`, and no cash leg. Rows already claimed by the incoming source are excluded: a Plaid arrival cannot claim a row that a current bank record already stands behind, and another line of the same file cannot claim a row another line already matched. Candidates are ranked by shared lowercase alphanumeric description tokens of at least three characters, then by lowest id. When one bank sync delivers several records of the same day and amount, they compete by name for the rows, so the order of delivery does not decide. One-to-one claims let the ledger count per day and signed amount equal the maximum across sources, preserving separate same-day purchases. Pending Plaid rows keep their pending hold, a trade with a cash leg follows [its own rule](#a-trade-that-two-sources-give-2026-12-28), and explicit owner choices (a candidate, a separate occurrence or leaving the row for review) override the automatic link. A candidate the owner chose for one line is never claimed automatically by another line.

[Actual Budget's `reconcileTransactions`](https://github.com/actualbudget/actual) is prior art for linking imported transactions without a per-row prompt. Its ±7-day window is rejected here: monthly statement boundaries can move a payment across months, and repeated daily amounts make a multi-day window ambiguous. Requiring the same day limits automatic links to occurrences the sources agree on.

## Scope of earlier decisions

This decision supersedes only the indicated parts of these records.

- [ADR 0017](0017-event-sourced-quantity.md) for the treatment of imported snapshots.
- [ADR 0019](0019-ai-assisted-statement-import.md) for cross-document identity and withdrawal.
- [ADR 0023](0023-confirm-reconciliation-differences.md) for the correction of a confirmed opening and its proven adjustments.
- [ADR 0028](0028-linked-card-statements.md) for the later review of an existing statement decision.
- [ADR 0030](0030-card-openings.md) for extending an opening with earlier, covered activity.
- [ADR 0031](0031-plaid-holding-links.md) for the handling of ledger-only symbols.

## Verification and recovery

`TestReconcileSources_HTTP` exercises upload, staged commit, provider replay, correction and withdrawal with synthetic data. `TestAutoLinkSources` covers automatic cross-source links in both arrival orders, format overlap and explicit overrides. `TestPlaidSecurityTransfers_ReplayFromRetainedSources` covers account-specific matches. See the [product contract](../product/PRODUCT-CONTRACT.md).

Migration 67 is additive and leaves earlier data in place. Retain the new tables and receipts on rollback. After new evidence is saved, an older image's import undo cannot see shared support. Suspend affected writes until the compatible version is restored.

## Investment automatic openings (#901)

Earlier covered investment activity reduces an automatic holdings opening by its signed net and moves the opening's start back once. Both legs of a trade are verified against fresh booked rows and the original report for their account and asset; a single row cannot borrow another security's trade. An opening without activity uses the report's local calendar day, which is not proof of an activity start. Same-day uncertainty, missing coverage, partial or conflicting reports, confirmations, correction receipts, import protection, withdrawals and adjustments keep the original opening and difference. An old opening keeps its date on replay, upgrade or timezone change; only newly booked eligible history applies the same evidence rule. See `TestPortfolioOpeningLateActivity`.

Withdrawing absorbed investment activity reverses exactly that row's signed contribution to the automatic opening once, restoring the report's positions and valuation unless the opening is protected or another reconciling entry exists. See `TestPortfolioOpeningLateActivity`.

## Amendment (2026-12-24): a matched symbol is valued as the holding it belongs to

The owner's match was read only by the current valuation. Past months and income still looked for a price of the old symbol, which no market lists, and stayed incomplete. The match in `activity_asset_choices` now applies wherever a ledger entry or a past quantity is valued, and it decides which daily closes are saved ([AssetMatchesSQL](../../backend/internal/repository/current_holdings.go)). Entries keep their own asset and quantity, and a fresh bank report of the symbol still takes precedence. This replaces "Count its units only in the comparison" above and, for these matches, the rule of [ADR 0031](0031-plaid-holding-links.md) that choices change current holdings only.

Rejected: a fixed list of old names in the price sources (0.68.1, never deployed). It would repeat for every account a choice that belongs to one, and the quantity under the old name would stay unconfirmed. See `TestPlaidSecurityTransfers_ReplayFromRetainedSources`.

## Importing activity the bank does not give (2026-12-27)

A bank can report trades and leave out deposits. The opening then holds every deposit ever made, dated to the first trade, and past days show too much cash. Offbook took only entries from before that date out of the opening, so a deposit between the first trade and the connection was added on top: the balance was too high by the deposit, and the past stayed as it was.

The amount of an automatic opening is what its first report leaves unexplained. So it speaks for every day before that report, whatever date the opening carries. Each imported entry from before the report's local day comes out of it, on either leg of a trade. The present balance does not move, and each past day follows the entries. This is the rule that late bank activity follows for an opening without activity of its own. It holds for every investment and crypto account and every asset. A bank, card or loan account derives its opening from its statements ([ADR 0051](0051-statements-settle-balances.md)) and needs none of this.

- An entry on the day of the report still asks, because the report can be from before or after it. For a trade that holds when the opening of either side was reported that day. A later entry changes the balance.
- An opening that the owner confirmed, or that a statement proves, keeps its amount.
- A record that waited for the owner and turns out to be an entry of its own follows the same rule, from a file or from the bank. On the day of the report that answer adds it to the balance.
- Undoing an import puts the amounts back and gives the opening the day it had before any import, or that of the earliest entry that remains.
- An asset whose report left nothing unexplained has no opening. An entry that is imported for it shows as a difference.

Openings already in the ledger keep their amount until something is imported. There is no migration. See `TestImport_RedrawsTheDaysBeforeTheConnection`.

## A trade that two sources give (2026-12-28)

A file and a bank connection often list the same trades. Offbook linked matching cash entries by itself and asked about every trade, so an ordinary brokerage export became a list of questions whose answer was always the same.

Two trades in one account are the same trade when the asset, the signed units, the signed cash and the day are the same. They now link one-to-one like cash entries, whichever source comes first. The number of equal trades is the larger of the two sources, so two equal purchases on one day stay two.

- Same asset, units and day with different cash: a fee or a spread that one source leaves out can be the reason, or it is another trade. If both sources list as many such trades and, in the order of their cash, each pair differs by at most 3%, they are the same trades and link; the ledger keeps its cash. 3% is our own choice. Otherwise Offbook asks, and the owner can link the two or keep both. See `TestAutoLinkTrades_Fees` ([#1338](https://github.com/gregwym/offbook/issues/1338)).
- A source can round the cash of a trade to the cent while another keeps units times price. Two amounts that differ by less than one cent are the same cash. The ledger keeps the amount it has.
- Units without cash on one side: these are never linked to a trade.
- An answer from the owner goes before an automatic link, and the preview keeps every link in a folded list where the owner can change it.

The preview first says what the import brings, what it does to today's balances and how many answers are open. It lists only the questions. What Offbook settled is folded. See `TestAutoLinkTrades` and `csv-brokerage-overlap.spec.ts`.

## Lines that are no entry (2026-12-28)

An export often ends with its terms, and those lines were listed in red as rows without a date. A line of a CSV above the first or below the last transaction is a note when it has no date and no number in any column of money, units or balance. Notes are not rows: they are counted apart and folded, with their text. A line that has a number but no date is still shown as skipped, and so is a line of text between two transactions, because it can be a damaged one. When no line of the file can be read, the columns are wrong, and none is a note. See `TestParseCSV_NotesAreNoRows`.

A dated line whose money and units are all empty or 0 is a note too, whatever its words are, because importing it would change nothing. Such a line used to ask for an activity that no answer could settle. A line that ends before its amount, or that has a number in a column without a meaning, stays a question. See `TestParseCSV_LinesThatMoveNothing`.

## Trades that add up (2026-12-28)

An order can fill in parts. A bank then lists each part and a file one line, or the other way round, and the trade counted twice. When no single trade fits, the trades of one asset, day and direction are compared as totals: all lines with all entries, then one line with all entries, then all lines with one entry. When the units are equal, and the cash is equal within half a cent for each amount added, they are the same trades and link by themselves, whichever source came first. When only the units are equal, Offbook asks once for the whole group. It never searches for a selection that happens to fit, as with [shares without cash](0057-stock-plan-statements.md).

A bank can also send only some of the parts, when its history starts in the middle of an order. When one line of a day and direction is left, and the entries left over have fewer units at the price of the line, they are parts of it. The import adds the rest, so the units count once, and the preview says how many were there already. Two lines left over, or another price, leave both sources as they are.

Known limits: a group in which one source also has another trade of that asset, day and direction is not found, and both sources count. The same goes for parts that arrive in two different syncs. See `TestTradeTotalsOfAFile`, `TestPartTrades` and `TestBankTradesThatAddUpToAFile`.

## AI reads a whole CSV, the numbers decide (2026-12-28)

AI used to read only the lines whose activity no rule knew. It could not see how a file words its other lines, and other questions that the words answer went to the owner. Now one request holds every line with a date, and each symbol with its name. A line has all of its cells under their headings, because the direction, the type and the details can stand in columns that the import does not use. A column that identifies a person or an account is left out, and in a column without a known meaning, which is every column while AI names them, every word or number with five digits or more is masked, except a date, a price or an ISIN. A text without a date stays on the server, also when it stands in the date column. It returns the activity of the open lines, the asset type of each symbol, and pairs of symbols that are one security under an old and a new ticker. It is sent only for a file that the owner agreed to send, also when the owner first had to choose columns, and only if the preview leaves an open activity, an unknown asset type or a security below zero. A file with more than 300 lines or 50 open ones goes in parts, and each part lists the securities of the whole file. A part whose answer is cut off is read again as two halves. A part without an answer does not hold back the others, and the preview says that it happened. Two different answers about one symbol leave it to the owner. An import never asks AI. It is read in the background with the same limits and the same thinking depth as a PDF ([ADR 0019](0019-ai-assisted-statement-import.md#10-one-pipeline-for-every-file-december-2026)).

- Dates, units and amounts come from the file. A line that the file explains itself is not overruled.
- A type that AI read is used only for a symbol that neither the file nor one existing asset settles.
- Two symbols become one asset only if neither ends below zero together, and either one of them would alone or the ledger already has trades of the file under the other symbol. A bank can list old trades under the new ticker, and they would count twice. The symbol of today is used, or the old one if only that has entries, because an import moves no entry to another asset. Two symbols that both have entries stay apart. A later file follows what the first import did.
- A security that ends below zero is a question for the owner in any case. It does not hold back the import, because an earlier purchase can be missing from the file.
- Some files print the units or the cash of a trade without a sign, or the cost of a purchase as a positive amount. The word then gives the direction, if no other trade of the file has the sign that is missing. For an activity that AI or the owner chose, the other lines also have to show it, or the units times the price are the money. A sale with negative units and positive money says nothing about the cost of a purchase: only a purchase with negative money shows that the money has signs.
- An exchange lists everything that moved and prints what it was worth in the column of money. On a line that is no trade, money that is the units times the price is that value, and it moves nothing. It is also that value when the money differs from the units times the price by the fee printed on the same line, within two cents for the rounding of the subtotal and the fee. The fee has to be smaller than the value, and its column has to explain the difference on most lines where it has a value, so a balance that happens to match one line is no fee. Money against the units in a file that signs its money is still another movement, and the line stays open. Income that arrives in the units themselves, such as staking income, is a reward and not interest.
- Lines whose words and signs are the same are one question to AI, also where a rule refused them. The answer is checked again on each line.
- An asset that is the currency of the line, with as many units as money, is money. A word for money or units going out turns units that are printed without a sign, if the file never prints that word with a negative number. Units with more than 18 decimals are rounded to the 18 that the ledger keeps. See `TestParseCSV_ExchangeHistory`.
- A connection can label a coin as a currency. If the account has entries of a symbol on that asset only, the lines of a file go there too, as the connection's own records do. See `TestImport_CoinThatTheConnectionLabelsAsMoney`.

The checks cannot find a wrong type, a wrong pair that happens to add up, or a line whose activity AI misread and whose signs fit all the same. The preview marks what AI read, and the owner can change each answer. See `TestImportCSVSymbols_*`, `TestReadCSVFile_Parts`, `TestParseCSV_TradeSigns` and `csv-whole-file.spec.ts`.

## How a CSV is written (2026-12-28)

Real exports were refused or read wrong for reasons that have nothing to do with who wrote them. A CSV does not say how it is written, but all of its lines agree on it. Each rule below reads the file as a whole, and no rule knows an institution, a heading or a phrase.

| Rule | Why it holds | What it does not do |
|---|---|---|
| The cells are separated by the character, of comma, semicolon and tab, that cuts the most lines into the same number of cells. | A table has one width. | |
| Numbers have a decimal comma if one of them reads in no other way and none has a decimal point. | One program writes all numbers. | `12,34` next to `1,234.50` stays an error. `1,250` alone is a decimal only between semicolons, which are there because the comma was taken. |
| If the usual order of day and month does not read every date, the only order that does is used. | `24/08` says what `09/08` means. | When all days are 12 or less, the usual order stays, and the owner can change it. |
| The rows that AI sees are the ones that fill the most columns and add the most new words, up to eight. Rows without a date come last. | The first rows of an export can be the least typical. | They do not decide anything. |
| If AI names a date column that is empty on half of the lines of money, and one other column dates all of them, that one is used. The order of day and month comes from the file, whatever AI says. | Every transaction has a day. | With two such columns, the owner chooses. |
| Money out is positive if the cell that AI quotes for it is, and the one for money in is not. The balance of the file overrules both. | A quote can be checked, "the signs are the other way round" cannot. | A column without any sign says nothing about the direction, see the next row. |
| If no amount has a minus sign, and AI quotes a positive cell for both ways or the file has an activity column, the activity of each line gives the direction. Dividends, rewards and deposits came in, fees and withdrawals went out. AI is asked about the other lines. A line that it cannot tell stays open for the owner. | Money that goes both ways without a sign looks right in the preview and is wrong by twice its amount. | It needs the two quotes, so AI is asked for them also when all headings are familiar. It does not apply if the owner chose the columns, or without AI. "Interest" and "Transfer" alone do not say the direction. If the balance of the file explains the amounts as they are, that decides. |
| A currency code in a column that nobody named is a question, unless it is the account's own. AI names the column or the code of the money, and a code must not contradict a column that is full of codes. Next to a column with several codes, the heading of the money has to state it. | Money in the wrong currency looks right. | AI can still name the wrong one of two columns with codes. The preview then refuses lines that are not in the currency of the account. |
| A split needs units. | It moves no money. | |
| A date can have a time or a second date after it. | Neither changes the day by which the file lists the line. | Any other text next to a date is refused, and so is a number between two dates. |
| An ISO code in an amount is its currency. | It says so. | Other letters stay an error. A holdings file, a balance and a line of a document have no place for a currency, so a code there is refused. |
| 0 units, or 1 without a security, on a line of money are no units. | Nothing moves. | A trade needs its units. |
| Units on a dividend, interest or fee line are what the money was counted on. | Income moves money only. | Units that came in for money that went out are a purchase, even if AI or the owner calls the line a dividend or interest. A tax on a dividend looks the same as a purchase, so for a fee the word decides, unless the units times the price of the file are the money: that is a trade. |
| If a sale has positive units and no units are negative, the units of the file have no direction. Units that move without money get it from the word: a deposit came in, a withdrawal went out. | A file prints signs or it does not. | "Transfer" alone does not say it, so the line stays open. Nothing is guessed. |
| Units and price times 100 are the money, and the text has at least two numbers: a contract, not the security whose symbol it prints. | For a security the factor is 1, and a line that any column explains so is one. A contract is for 100 units, with an expiry and a strike price. | Offbook refuses it and says why, because it cannot value one. |
| A line without a date whose money is the sum of the others is a note. | It is their total. | Any other number without a date stays a question. |
| Money and units of 0 are no note if a column of numbers has text on that line. | Its cells do not stand below their headings. | |

If a file with units has no known activity, security or money column, AI is asked for the columns that are missing, under the consent that the reading already has. Without the activity, a file that prints no signs would turn each sale into a purchase. Columns that were matched stay as they are. A trade whose units stand only in its text stays open: AI says that it is a trade, but no number comes from AI.

A running balance confirms the money column when most of the lines of each currency follow from the one before, because an export can leave lines out.

See `TestParseCSV_*` in `csv_format_test.go`, `TestImportCSVMapping_CompletesAFileOfUnits`, `TestImportCSVMapping_DirectionInAnotherColumn`, `TestImportCSVMapping_CurrencyIsNeverSilent` and `TestApplyMappingProposal_*`.
