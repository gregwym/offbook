# ADR 0058: Entries lead with a readable name, kept beside the ledger

## Status

Accepted for [#1117](https://github.com/gregwym/offbook/issues/1117). Extends [ADR 0043](0043-one-classification-flow.md) and keeps the ledger fields of [ADR 0046](0046-private-fields-with-their-rows.md) untouched.

Amended on 2026-12-26: Organize shows these names and joins what it shows by them, names say who and what for, and names that would be refused today are asked about again. See [Names in Organize](#names-in-organize).

Amended on 2027-01-01 for [#1333](https://github.com/gregwym/offbook/issues/1333): every imported file gets these names, entries from a bank connection get a local one, and reports group by the name. See [Every source, and reports](#every-source-and-reports). It replaces what is said below about CSV as the only source and about report keys.

## Context

A CSV export often carries bank templates such as `ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING`. The existing cleaner (`merchant.CleanDescription`, #588) removes some prefixes and store numbers, but the reference numbers and channel words remain. `txDisplayName` had no merchant name to prefer on these rows, so the list showed a long string that nobody wants to read. Users should not have to re-import old files or rename each row by hand.

The same description and direction are also what grouping, deduplication, categorization and matching read. Changing `description`, `description_clean` or `merchant_name` in place would change those matching keys and reports.

## Decision

**A separate cache holds the readable name.** `csv_display_names` stores one row per user and transaction with an `input_key`, the resolved `display_name`, the model's `ai_name` (null until answered), retry metadata and timestamps. `csv_display_name_calls` records each request for the shared daily budget. Migration 97 adds both; no ledger column, classification field or matching key changes. The cache is recomputable from each CSV flow row's description, amount direction and, for what an investment account earned, its category. Undoing an import does not erase a successful template answer.

**Reuse the existing cleaning first.** `merchant.CSVDisplayInput` uses the cleaning of `CleanDescription` and then drops channel boilerplate, dates, reference keywords, long account-like numbers and codes a system made up for one entry (`Q1W2E3R4T5`), while keeping brands with digits (`7-Eleven`, `1800FLOWERS`). It keeps the bank's capitals, which tell an abbreviation from a word. Email addresses, URLs, credentials and long numbers are removed before anything reaches the model. `CSVDisplayKey` hashes the direction and lower-cased cleaned template without truncating it, and the storing row keeps the user ID, so identical templates within one user share one question while two people never share a cache entry. Different templates, differing suffixes, numeric brands and directions stay apart.

**What an investment account earned is part of the name (2026-12-28).** A brokerage file can describe interest as "Transfer from Example Bank" and say what it is only in its activity column. In an investment or crypto account, money in that is filed under Dividends, Interest or Rewards is named so: "Interest from Example Bank" (`merchant.CSVNameText`). The category is what the file, AI or the owner decided ([ADR 0047](0047-investment-categories.md)), so filing the entry later corrects its name too, on the next naming pass. A name that is there already gets the kind at once ("Transfer from Example Bank" becomes "Interest from Example Bank"), also while the model is off, and its template is asked about once more. The key covers this text, so the same description under another category is another template. A description that says the kind itself keeps its key and its name.

**The model gives a short name; local rules stay the fallback.** The organizer's existing `Work`/`Pass` loop runs the naming pass after classification. It uses the same resolved categorization provider, client factory, batch size, daily call budget and failure backoff through the optional `categorization.Namer` capability. Each request contains only de-identified description rows and directions. Valid answers are saved; partial answers keep their readable rows and the unanswered rows are tried once more on their own. A reply the model cut off is asked again with half as many rows, the same rule classification uses, until each row has an answer; only a row cut off alone gets a retry time and leaves the rest of its batch alone. Every request, re-asks included, counts against the daily budget, and what the budget cannot reach waits for the next day. Garbled, empty or control-character answers are rejected, and so is a name that no longer says who was paid, or what for when the bank's text names nobody; there is no arbitrary character cap. Model output is stored as text, never executed or treated as an instruction. A provider failure, exhausted budget, disabled model or missing row leaves the trustworthy local short name (`merchant.LocalCSVDisplayName`) visible and retries later without blocking classification, import or other rows. A changed description or direction invalidates that row's cache entry.

**One read field everywhere.** `Transaction` gains a derived `csv_display_name` field, filled on read by the transaction repository for source `csv` flow rows only. Every cache row materializes its resolved `display_name`: the model answer when one exists, otherwise the local short name, copied from a matching template answer when available. `TransactionService.List`/`Get`, MCP transactions and the transaction search filter use the same service/repository path. Search materializes missing rows for that user first and matches the same `display_name` the list shows (plus raw description and merchant name), preserving account permissions and pagination. The background pass also materializes local names while the model is off, and a search before that pass fills the missing entries on demand. The field is never used as a merchant, category, rule, history or report key.

**Frontend priority.** `txDisplayName` prefers a user or rule merchant name, then `csv_display_name`, then the old cleaned description and raw description fallback. The list and drawer title lead with it, buttons keep the bank wording and the drawer still shows `Bank description` with the original text.

### Names in Organize

Organize showed the bank's text and grouped by it, so one payee with a new code in every row became many decisions.

- **Shown.** A group and its rows lead with the name the Transactions page shows; the bank's text stays beside each row.
- **Joined.** Rows are one group when they share the name, the purpose in the bank's text (rent, payroll, tax, mortgage, refund and so on), the currency and the direction. The purpose keeps rent and a card payment apart when the model gave both the same name. A name that does not say whom the bank's text names first, such as "Transfer out" or "Rent payment", joins nothing; the bank's text decides then. A group splits again when its parts have different suggestions, and starts selected only when every part does.
- **Never matched.** The question to the model, its saved answer, rules, the owner's history and the improvements still compare the ledger's own text ([ADR 0043](0043-one-classification-flow.md)). A name can therefore change at any time without losing an answer or a rule. The price: one group can stand for several questions, and two payees whose names start alike can share one group when the model shortens both to that. The bank's text and the choice per row are the way out. Automatic classification works per question and never sees these groups.
- **Whole.** Name, bank text and account are never cut off, a group of one shows the bank's text without opening, and each transaction opens its original records on top of Organize. Choices stay as they are.
- **Same payee, same name.** One template has one name in every account and file of a user. A request also carries up to 100 names in use, so that another template of the same payee gets the same spelling.
- **Better rules, better names.** The key has no version. An edit of the description or direction drops the cache row, so a row whose key no longer fits its description was made by an earlier cleaning: its template is asked about again. So is a name that today's checks would refuse. The old name stays visible until the new answer is there, within the daily budget and the usual backoff; every other name is kept without asking. Nothing is migrated. An older release keeps the names whose template it cleans the same way and asks again about the rest.

### Every source, and reports

Only CSV rows had a name, although a PDF or a photo carries the same bank text. Reports read the bank's text of every row, so payments to one person with a new confirmation number each time were a line each.

| Entry | Name without a merchant name |
| --- | --- |
| From a file: CSV, PDF, photo | The model's, in the same pass, budget and retry as before. The local one until then, or while the model is off |
| From a bank connection | The local one. Most of these have a merchant name from the bank already, so the model is never asked about them. One with exactly the text of an entry from a file takes the answer that is there |
| Typed by hand | None. It stays as typed |

- **One rule.** `fileSources` and `namedSources` in `repository/csv_display_names.go` are the only place that says which sources these are. Nothing is imported again: the next pass finds the entries that have no name.
- **One name everywhere.** `payeeName` is the merchant name, else the name stored here, else the bank's text, as in `txDisplayName`. Top merchants, the merchant groups, details and filter of Reports, recurring charges, loan principal and investment income read it. A merchant name from the owner, a rule or the bank still comes first.
- **Reports group by the current name.** This ADR used to rule that out, because a model may write a name differently tomorrow. That still keeps names out of rules, history, saved answers and duplicate checks, where a changed name would lose somebody's choice. A report saves nothing: it groups what is there when it is opened. A changed name moves an entry to another line, and the line, its details and the merchant filter move together. Amounts, totals, categories and budgets never depend on it.
- **Names before reports.** A report first stores the names its accounts are missing, as search does, so an entry that arrived a second ago is on the right line. It reads only entries without one, never asks the model, and writes them in batches.
- **Codes.** The cleaning also drops codes behind Conf, Confirmation, Reference Number, REFID, Trace and PPD or CCD ID, and a long mixed code after a payee. A label counts only with a mark or at least three digits after it, so "Foreign transaction fee" and "Term loan payment" stay whole. A short code without a label can look like part of a name and stays; the local fallback name can therefore end in one, such as "Transfer To Sav Abc". Dropping a trailing word without a label would also drop real distinguishing names, so this is a known limit until a rule can tell the two apart.
- **Household.** Names follow [ADR 0065](0065-household-sharing-levels.md): an account shared for reports only adds to the line with its name, and its entries are not listed.

The table, its columns and the field `csv_display_name` keep their names, so that there is no migration and an older release reads the same data.

## Alternatives

- *Ask the model about bank connections too.* Banks send a merchant name for most of these, and the rest are mostly transfers that the local cleaning makes readable. It would cost requests for little.

- *Use the readable name as the matching key of rules, history and saved answers.* It would join more, but a model writes the name and may write it differently tomorrow. Rules and answers would then stop matching without anybody changing them. Rejected.

- *Rewrite `description` or `description_clean`.* Cheap to display, but changes deduplication, rule matching and the owner's history. Rejected.
- *Only clean locally without a model.* Readable for simple templates, but cannot turn a bank's `DEPOSIT FROM NORTHWIND PAYROLL TRACE ...` into a natural title or reliably separate purpose from boilerplate.
- *Ask the model for every row.* Costs one question per transaction and sends repeated templates again. Grouping by cleaned template and direction asks once per pattern.
- *Block import until names are ready.* A slow or failed model would hold money data back. The ledger commits first and the cache fills in the background.

## Consequences

New and old imported rows show a readable title without a new screen or action. The model can be off or down and users still see a local short name; when it recovers, missing names fill automatically. Existing classification, import, undo and ledger calculations are unchanged.

Migration 97 adds `csv_display_names` and `csv_display_name_calls`.

See `csv_groups_test.go` in `internal/service/organize`, `TestCSVDisplayNamesHistory`, `TestCSVDisplayNamesFallback`, `TestCSVDisplayNamesSayWhatWasEarned`, `TestCSVDisplayNamesOfEarlierImports`, `TestCSVDisplayNamesPreserveLedger`, `TestDisplayNamesBySource`, `TestReportsNamePayeesLikeTheList`, `TestOtherReportsUseShortNames`, `TestNamingTakesAFixedNumberOfStatements`, `txName.test.ts`, `TransactionsPage.test.tsx` and `acceptance/transactions/csv-display-names.spec.ts`.
