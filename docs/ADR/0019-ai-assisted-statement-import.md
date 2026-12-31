# ADR 0019: AI-Assisted, Format-Adaptive Statement Import

Per-user extractor selection and cloud egress details are superseded by [ADR 0037](0037-global-ai-use-cases.md); deterministic validation and commit/undo rules still apply. [ADR 0057](0057-stock-plan-statements.md) covers stock plan statements. [Section 9](#9-a-long-statement-is-read-in-parts-december-2026) replaces the single request of section 7, and [section 10](#10-one-pipeline-for-every-file-december-2026) replaces its separate path for CSV.


## Status
Proposed.

Extends [ADR-0004](0004-plaid-before-csv.md) (CSV after Plaid), [ADR-0005](0005-pluggable-ai.md) / [ADR-0012](0012-ai-provider-resolution-and-household-routing.md) (pluggable AI providers + per-user resolution), and the M10 invariant that **the app never invents transactions** ([ADR-0013](0013-position-based-account-model.md)). Builds on the CSV import vertical slice shipped in #330/#331.

## Context

CSV import (#331) ships with deterministic parsing: header auto-detection with a manual column-mapping fallback when autodetect fails. It works, but it has three gaps against the owner's product vision:

1. **Format rigidity.** The user can be asked to map columns. PDF and photo statements have no usable column structure at all. Every new bank layout is a potential dead end.
2. **One format per code path.** CSV, PDF, and photo would each need bespoke parsing logic.
3. **No accuracy signal.** A mis-parsed row looks identical to a correct one until the user eyeballs it.

The owner reframed import (June 2026):

- **All import kinds auto-adapt format** — including CSV. The user never specifies a layout.
- **The user's chosen AI provider** is used to ensure accurate extraction across arbitrary formats.
- **Low-confidence extractions are surfaced**, never silently committed.
- **Providers stay behind a common Go interface** so new ones plug in as adapters.

This collides with two load-bearing invariants:

- **Private details.** A raw statement (CSV/PDF/photo) contains account numbers, holder names and addresses, which no other AI request includes ([ADR 0046](0046-private-fields-with-their-rows.md)). Routing a statement through a cloud provider is a deliberate, new egress event.
- **"The app never invents transactions."** LLMs hallucinate; money is `NUMERIC(30,18)`. An LLM's extracted amounts/dates cannot be trusted as facts.

## Decision

Introduce an **Extractor pipeline** in front of the existing import trust boundary. The `ingestion.ParsedRow` → import-service `preview → dedup → commit` flow is unchanged and remains the only path that writes transactions. We add a strategy layer that *produces* `ParsedRow`s from any input.

```
file (csv / pdf / image)
   │
   ▼
Extractor registry  ── tries in order, escalates on low confidence:
   1. deterministic  (CSV headers)                 free · exact · on-box
   2. AI extractor   (user's configured provider)  "auto-adapt any format" — all PDFs + photos
   │  emits ParsedRow[] + per-row confidence + document metadata (detected totals)
   ▼
Deterministic re-validation + reconciliation
   · every AI-extracted field re-parsed through the existing date/decimal validators
   · row sum reconciled against any statement total/balance-delta the extractor detected
   · for digital PDFs, the pure-Go text layer (if present) is an extra reconciliation cross-check
   ▼
ImportStatement pipeline (today's ImportCSV, generalized):
   preview → confidence-gated review → commit
```

### 1. Deterministic-first, AI-fallback

For **CSV**, the deterministic parser runs first; AI is invoked only when autodetect misses a required field. CSV is already exact, free, and on-box, so spending tokens/egress/hallucination-risk on it is strictly worse.

For **PDF and photo**, there is no deterministic path worth gating on. Pure-Go PDF text extraction only reliably covers *clean digitally-generated* statements — getting glyphs out is tractable, but reconstructing the *table* (which token is the date, which is the amount) is not, and scanned PDFs have no text layer at all. Rather than ship a fragile "digital-PDF-only" parser, **all PDFs and photos route directly through the AI extractor.** Where a digital PDF *does* carry a text layer, it is extracted (pure-Go, no CGO) and used purely as a **reconciliation cross-check** against the AI's output — never as the primary parse. (Decision recorded June 2026, superseding the earlier "standalone text-PDF phase".)

The user never specifies a format either way: CSV autodetect handles the common case, AI handles everything else.

### 2. Extraction is a distinct trust context from chat

We do **not** overload `ai.Provider.Stream` (the chat surface, which is PII-banned by construction). We add a sibling capability in `service/ai`:

```go
// DocumentExtractor turns raw statement bytes into candidate rows.
// Implementations: claude (vision + text), ollama (vision-capable models).
type DocumentExtractor interface {
    Extract(ctx context.Context, doc Document) (*Extraction, error)
    Name() string
}

type Document struct {
    Filename string
    MIME     string // text/csv, application/pdf, image/png, image/jpeg
    Bytes    []byte
}

type Extraction struct {
    Rows      []ExtractedRow   // each carries its own Confidence
    DocTotals []decimal.Decimal // detected statement totals, for reconciliation
    Notes     string
}

type ExtractedRow struct {
    Date        string          // raw; re-parsed deterministically downstream
    Amount      string          // raw; re-parsed to decimal downstream
    Description string
    Confidence  float64         // 0–1, provider-reported, treated as a hint only
}
```

Extraction gets its **own egress + consent rules**, separate from the chat provider's hard PII ban. The `ProviderResolver` (ADR-0012) is reused to pick the user's provider; a parallel resolver method (or a capability check) selects the extraction-capable provider.

### 3. AI output is data, never truth

Every field an extractor returns is re-parsed through the **existing deterministic validators** (`ingestion.parseDate`, `parseAmount`). A row whose amount/date fails re-parsing is marked `error`, exactly as a malformed CSV row is today. Where the extractor reports a document total, the sum of extracted rows is **reconciled** against it, and a mismatch is shown on the preview. This is the mechanical guard for "never invent transactions" — the LLM can only *propose* rows; deterministic code decides whether each is admissible.

### 4. Confidence surfaces in the existing preview

`ImportRowResult` gains `confidence float64` and `needs_review bool`. The preview sorts low-confidence and unreconciled rows to the top. No new surface — the preview step already exists and already writes nothing.

**Notices inform, the owner decides (December 2026).** The first version refused to import until the owner acknowledged each notice, and refused outright when a page was missing or totals did not add up. Those refusals are gone. Low confidence, a missing page, an unbalanced total or another account's number are notices beside the rows. Import saves every row Offbook can read, skips the rest, and lists each skipped row and holding with its reason, before and after the import. The importer refuses only what it cannot save: an unreadable file, an expired or already finished preview, or a preview the ledger has overtaken, which is recalculated and shown again.

### 5. Egress posture: cloud now, redaction later, locality is the user's provider choice

- **Now:** the user's configured provider parses the statement. Ollama users stay fully on-box; Claude users perform a deliberate, **consented** upload (explicit "this sends your statement to <provider>" confirmation per import) recorded in an audit trail.
- **Locality is the user's choice**, expressed by which provider they configure — we do not impose a local-only restriction.
- **Future:** a redact-then-send pass (strip account numbers/names before a cloud call) is a planned enhancement, not a launch blocker. It is explicitly deferred because it is brittle for free-text descriptions and effectively impossible for photos.

### 6. Provider plugins stay Go-native

New extraction providers are **Go adapters** implementing `DocumentExtractor`, selected via the existing resolver and per-user settings. We reject a Node.js adapter sidecar: it would add a third runtime, a deploy surface, and a new trust boundary to a Go + Postgres + React stack for no capability the Go interface can't express.

### 7. AI extraction runs once; commit applies *staged* rows (added phase 2)

A subtlety the CSV slice didn't have: **CSV is parsed twice** (once for preview, once for commit) and that's safe because parsing is deterministic — both passes yield identical rows. **An LLM re-run is neither free nor deterministic:** a second call is a second egress and may return *different* rows than the ones the user reviewed, silently breaking the review-before-commit guarantee. So AI extraction must run exactly once.

Decision: the AI path is **stateful and job-staged**. CSV stayed stateless until [section 10](#10-one-pipeline-for-every-file-december-2026).

- **Extract (preview):** `POST /imports?account_id=` with `consent=true`. The handler resolves the user's provider, runs the `DocumentExtractor` once, re-validates + reconciles, and **stages** the resulting rows in an `ingestion_jobs` row (`extraction JSONB`, `status='extracted'`). It returns the same `ImportResult` preview shape plus the `job_id`. This is the single egress event and is audited here.
- **Commit:** `POST /imports/:id/commit`. Loads the staged rows for the session user, re-validates them again, dedups, inserts, and marks the job `completed`. **No second AI call.** Ownership is enforced on `ingestion_jobs.user_id`.

`ingestion_jobs` becomes the import audit trail *and* the AI staging store. It gains `user_id NOT NULL`, `provider`, `extractor` (`deterministic`|`ai`), `consented_at`, and `extraction JSONB`; the `source` CHECK widens to include `photo` (and `transactions.source` likewise). Stale uncommitted `extracted` jobs need eventual cleanup — filed as a follow-up, not a launch blocker.

### 8. Money in on a card or loan (#721)

Money in on a card or loan is a repayment, a refund or a reward, and the wording of a line does not say which reliably. Imported rows are therefore filed like any other new transaction: by a rule, then by how the owner filed the same merchant before ([ADR 0043](0043-one-classification-flow.md)). There is no word list. Without an answer the row stays uncategorized, and until it has a category it counts as neither income nor spending, in every report and however it arrived.

The preview shows each such row with what it will count as and a category picker. The choice may wait until after the import. Choices travel as `row_categories` (`{row_key: category_id}`) with that one preview or commit request, where `row_key` names the exact source row, and are saved only as the category of the transaction. Preview and commit use the same code (`import_filing.go`).

SignCheck ignores duplicates, invalid rows and money in that already has a category, and still warns when purchases were exported as money in.

Updated by #1240 (December 2026): a loan's incoming row is principal paid back, not one of the ambiguous card credits above. It files without a category picker, and the owner's rules still come first. A loan statement also reports the principal still owed as its negative closing balance, so a loan with only a balance previews and imports. Credit cards keep the behavior above.

Updated by #1242 (December 29, 2026): every loan principal row defaults to the category `plaid_category_map` gives the bank payment of the same loan kind (mortgage to Rent/Mortgage, car to Transportation, student to Education, other to Transfer), so the loan account and the bank payment add to the same category and the total is interest, escrow and fees. The owner's rule and earlier choice for the account's principal come first. Reports have no loan branch. See [ADR 0061](0061-loan-model.md).

Updated by #1247 (December 29, 2026): the loan account books the whole payment received and, as negative rows, its interest, escrow and fees. The category above now cancels to zero, and each part counts in its own category. See [Payments on the ledger](0061-loan-model.md#payments-on-the-ledger-1247).

Updated by #1258 (December 30, 2026): a loan statement is checked by its payments and principal, not by entry counts or whole-payment summary totals: each payment's parts add up to its total, the payment list adds up to the printed period totals, and the principal rows add up to the printed period principal or the opening-to-closing change. The next payment's due amount is only a term and is never compared with what was paid in the same statement. See [ADR 0061](0061-loan-model.md).

### 9. A long statement is read in parts (December 2026)

One reply had to list every line of a statement, and it stopped at the output limit on a long one. A reasoning model also spends that limit on its thinking, so a statement could fail before the first line was complete. Nothing was saved, and the owner had no way around it.

- **The limit leaves room for thinking.** A statement request allows 32,768 output tokens, or 65,536 when the effort is high or not known. A model that refuses such a limit is asked again with half of it, down to 2,048, the smallest limit that statements were read with before.
- **Long statements go in several requests.** The printed lines with an amount decide the split: about 40 for each request, and a page without readable text counts as 25. Every request sends the whole file and names the pages to answer for, so an event told on two pages should be listed once. The first request also reads everything that describes the whole statement. Up to three more run side by side. A part that is still cut off is read again as two halves, and so is one with a page that the model says it did not read completely.
- **The parts become one statement before any check.** Lines of pages that another part answers for are dropped. The printed opening, closing and totals are then compared with all lines together, as before. If any part fails, nothing is staged. A page that the model answers but still calls incomplete when it is asked for alone is no failure: the preview names it, and the owner decides, as in section 4.
- **One more request compares the lines of all parts.** No part knows what the others listed. The model is shown the whole file with all lines and names those that tell an event twice. Code confirms what it names and leaves those lines out ([ADR 0057](0057-stock-plan-statements.md)). If this request fails, the reading stays as it is and the preview says so.
- **Every request goes to the one destination the owner confirmed.** Only a later part that the provider asked to slow down is sent again, after 20 and then 40 seconds. A whole reading ends after 30 minutes at most.

These numbers are ours. They only decide how the work is split, and none of them refuses a statement.

**An import stays in sight.** The Import window shows upload, read and check from the click, and how many pages are read. Every view of the account shows a statement that is being read, a preview that waits, and a failure with its reason. A failure leaves the page, the pending list and the Import window when the owner dismisses it, tries the same file again, or after seven days; its reading record stays in the database. `GET /imports` returns only failures that still need the owner, and each failure offers Dismiss next to Try again. A reading that a restart interrupted is a failure like any other: it is never sent again without the owner.

See `internal/service/ai/statement_parts.go` with its tests, and `acceptance/transactions/import-progress.spec.ts`.

### 10. One pipeline for every file (December 2026)

A CSV had its own way in. The upload request itself asked AI and waited, for 60 seconds about the columns and 100 seconds about the lines, with room for 16,384 output tokens. A PDF was read in the background, with minutes for each request and room for 65,536 tokens. At the same thinking depth the PDF was read and the CSV was not. Longer waits, more tokens and less thinking were each tried for the CSV. They changed when it failed, not why: the same work had two mechanisms with different limits.

Now a CSV, a PDF and a photo take the same steps:

1. `POST /imports` saves the file and answers with a job. Nothing is read in the request.
2. The import runner reads the file in the background. An extractor for its type turns it into staged content.
3. The window follows the job, also after it was closed or the page was loaded again. A failure keeps its reason and can be tried again.
4. `POST /imports/:id/commit` saves what is staged. It never asks AI.

- **One sender.** Every request about a file goes through one client. It knows the protocols, the output limit, the time limit, the wait when a provider is busy, and what a refusal means. The thinking depth is the one that the owner chose, for every kind of file.
- **The extractors differ in one thing.** For a CSV, the values come from the file, and AI only says what its words mean ([ADR 0032](0032-activity-evidence.md)). A CSV can therefore be read without AI, and stays readable when AI fails. For a PDF or a photo, AI copies the printed figures and code checks them and does the arithmetic: holding lots are summed per symbol and checked against a printed total, a split the statement prints as units before and after is subtracted, a trade’s net money is worked out from its printed gross amount and fees and taxes, and escrow plus separately printed mortgage insurance is added.
- **A CSV stages the file, not its rows.** The rows follow from the file, the columns and the choices of the owner, so each preview computes them again. AI is not asked again for that.
- **Another choice of columns is a new reading of the same job** (`POST /imports/:id/read`). The file is not sent up twice.

This changes the API: the answer to a CSV upload is a job, and `POST /imports/extract` is gone. Only the web app used either.

## Consequences

- The `ingestion` package stays the neutral row shape; a new `extractor` concern sits beside it. The import service method `ImportCSV` is generalized to `ImportStatement(..., source)` so `source` ∈ {`csv`, `pdf`} (and the AI path tags provenance) is set correctly. A line of the same file is recognized again by its source record ([ADR 0049](0049-source-records.md)).
- Two provider implementations must now support a second capability (extraction/vision). Providers that can't (no vision model configured) are simply unavailable for image import, surfaced in settings — mirroring how chat providers are hidden when unconfigured.
- A statement upload to a cloud provider is a genuine privacy event. It is gated behind explicit per-import consent and an audit record; the default-deny posture of the rest of the app is preserved by making the egress opt-in at the moment of import.
- Reconciliation needs a detected document total to be meaningful; when none is found, the batch falls back to per-row confidence + mandatory review rather than a hard total check.
- This supersedes the "defer photo, ship PDF-text only" interim decision: photo is no longer a separate OCR-dependency question — it routes through the AI extractor's vision capability like any other unparseable input.

## Rollout

Phased; each phase is independently shippable and merges via its own PR.

1. **Extractor seam (no AI).** Generalize `ImportCSV` → `ImportStatement`; introduce the `Extractor` registry with the deterministic CSV extractor only; add `confidence`/`needs_review` to `ImportRowResult` (deterministic rows = confidence 1, never needs review). Pure refactor; behavior identical.
2. **AI extraction capability (CSV fallback + all PDFs + photos).** Add `DocumentExtractor` to the provider layer; implement for the configured provider (text + vision); wire the fallback escalation + per-import consent + audit + row-sum reconciliation; extend the import modal for confidence review and file/image upload. PDF and photo enter the product here — there is no standalone deterministic PDF phase. A digital PDF's text layer, when present, is extracted pure-Go and fed in only as a reconciliation cross-check.
3. **(Future)** Redact-then-send pre-pass for cloud egress.

[ADR 0032](0032-activity-evidence.md) supersedes this decision for cross-document identity and withdrawal.
