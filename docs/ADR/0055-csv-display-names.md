# ADR 0055: Imported CSV rows lead with a readable name, kept beside the ledger

## Status

Accepted for [#1117](https://github.com/gregwym/offbook/issues/1117). Extends [ADR 0043](0043-one-classification-flow.md) and keeps the ledger fields of [ADR 0046](0046-private-fields-with-their-rows.md) untouched.

## Context

A CSV export often carries bank templates such as `ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING`. The existing cleaner (`merchant.CleanDescription`, #588) removes some prefixes and store numbers, but the reference numbers and channel words remain. `txDisplayName` had no merchant name to prefer on these rows, so the list showed a long string that nobody wants to read. Users should not have to re-import old files or rename each row by hand.

The same description and direction are also what grouping, deduplication, categorization and matching read. Changing `description`, `description_clean` or `merchant_name` in place would change those matching keys and reports.

## Decision

**A separate cache holds the readable name.** `csv_display_names` stores one row per user and transaction with an `input_key`, the resolved `display_name`, the model's `ai_name` (null until answered), retry metadata and timestamps. `csv_display_name_calls` records each request for the shared daily budget. Migration 97 adds both; no ledger column, classification field or matching key changes. The cache is recomputable from each CSV flow row's description and amount direction, and undoing an import does not erase a successful template answer.

**Reuse the existing cleaning first.** `merchant.CSVDisplayInput` calls `CleanDescription` and then drops channel boilerplate, dates, reference keywords and long account-like numbers while keeping short numeric brand tokens (`7-Eleven`). Email addresses, URLs, credentials and long numbers are removed before anything reaches the model. `CSVDisplayKey` hashes the direction and lower-cased cleaned template without truncating it, and the storing row keeps the user ID, so identical templates within one user share one question while two people never share a cache entry. Different templates, differing suffixes, numeric brands and directions stay apart.

**The model gives a short name; local rules stay the fallback.** The organizer's existing `Work`/`Pass` loop runs the naming pass after classification. It uses the same resolved categorization provider, client factory, batch size, daily call budget and failure backoff through the optional `categorization.Namer` capability. Each request contains only de-identified description rows and directions. Valid answers are saved; partial answers keep their readable rows and the unanswered rows are tried once more on their own. Garbled, empty or control-character answers are rejected; there is no arbitrary character cap. Model output is stored as text, never executed or treated as an instruction. A provider failure, exhausted budget, disabled model or missing row leaves the trustworthy local short name (`merchant.LocalCSVDisplayName`) visible and retries later without blocking classification, import or other rows. A changed description or direction invalidates that row's cache entry.

**One read field everywhere.** `Transaction` gains a derived `csv_display_name` field, filled on read by the transaction repository for source `csv` flow rows only. Every cache row materializes its resolved `display_name`: the model answer when one exists, otherwise the local short name, copied from a matching template answer when available. `TransactionService.List`/`Get`, MCP transactions and the transaction search filter use the same service/repository path. Search materializes missing rows for that user first and matches the same `display_name` the list shows (plus raw description and merchant name), preserving account permissions and pagination. The background pass also materializes local names while the model is off, and a search before that pass fills the missing entries on demand. The new field is never used as a merchant, category or report key.

**Frontend priority.** `txDisplayName` prefers a user or rule merchant name, then `csv_display_name`, then the old cleaned description and raw description fallback. The list and drawer title lead with it, buttons keep the bank wording and the drawer still shows `Bank description` with the original text.

## Alternatives

- *Rewrite `description` or `description_clean`.* Cheap to display, but changes deduplication, rule matching, Top merchants and historical grouping. Rejected.
- *Only clean locally without a model.* Readable for simple templates, but cannot turn a bank's `DEPOSIT FROM NORTHWIND PAYROLL TRACE ...` into a natural title or reliably separate purpose from boilerplate.
- *Ask the model for every row.* Costs one question per transaction and sends repeated templates again. Grouping by cleaned template and direction asks once per pattern.
- *Block import until names are ready.* A slow or failed model would hold money data back. The ledger commits first and the cache fills in the background.

## Consequences

New and old CSV rows show a readable title without a new screen or action. The model can be off or down and users still see a local short name; when it recovers, missing names fill automatically. Existing classification, import, undo and ledger calculations are unchanged.

Migration 97 adds `csv_display_names` and `csv_display_name_calls`.

See `TestCSVDisplayNamesHistory`, `TestCSVDisplayNamesFallback`, `TestCSVDisplayNamesPreserveLedger`, `txName.test.ts`, `TransactionsPage.test.tsx` and `acceptance/transactions/csv-display-names.spec.ts`.
