# ADR 0019: AI-Assisted, Format-Adaptive Statement Import

Per-user extractor selection and cloud egress details are superseded by [ADR 0037](0037-global-ai-use-cases.md); deterministic validation and commit/undo rules still apply.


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

- **PII isolation.** A raw statement (CSV/PDF/photo) contains the exact PII that `pii_store` isolates — account numbers, holder names, addresses. The entire `service/ai` package is architected (and test-enforced via `noimport_test.go`) so providers *never* see PII. Routing a statement through a cloud provider is a deliberate, new egress event.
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

Decision: the AI path is **stateful and job-staged**, while CSV stays stateless and unchanged.

- **Extract (preview):** `POST /accounts/:id/transactions/import/extract` with `consent=true`. The handler resolves the user's provider, runs the `DocumentExtractor` once, re-validates + reconciles, and **stages** the resulting rows in an `ingestion_jobs` row (`extraction JSONB`, `status='extracted'`). It returns the same `ImportResult` preview shape plus the `job_id`. This is the single egress event and is audited here.
- **Commit:** `POST /transactions/import/jobs/:job_id/commit`. Loads the staged rows for the session user, re-validates them again, dedups, inserts, and marks the job `completed`. **No second AI call.** Ownership is enforced on `ingestion_jobs.user_id`.

CSV keeps its existing stateless `POST /accounts/:id/transactions/import` (deterministic re-parse on commit) untouched, so the shipped CSV frontend and its contract are unaffected — the AI endpoints are purely additive. Unifying CSV onto job-staging is possible later but deliberately out of scope to avoid a contract break on a working flow.

`ingestion_jobs` becomes the import audit trail *and* the AI staging store. It gains `user_id NOT NULL`, `provider`, `extractor` (`deterministic`|`ai`), `consented_at`, and `extraction JSONB`; the `source` CHECK widens to include `photo` (and `transactions.source` likewise). Stale uncommitted `extracted` jobs need eventual cleanup — filed as a follow-up, not a launch blocker.

### 8. Credit-card credits on statement import (#721)

For a `credit_card` account only, new positive cash-flow rows in a preview carry optional `card_credit` information (nature, treatment, explanation, effective category, and a `row_key` identifying the exact original row). Classification happens after deduplication and overlap checks, and the preview and commit use the same decision: an explicit request choice wins, then a matching rule's category, then the owner's manual history, then the deterministic heuristic. An explicit clear card repayment (for example `Payment received` or an AutoPay payment received) is filed under the system Transfer category and excluded from income and spending; matching by sign, a bare `Payment`/`Thank you` word, or a same-merchant amount is not enough. A clear merchant refund offsets spending in its category; when no reliable original spending category exists the row says so and offers the category picker. The category can be chosen before or after import. Tax refunds, cashback, rewards, statement credits, and ambiguous credits keep their existing income treatment and can be corrected with the row's category picker. Credits filed under Income or an Income subcategory are treated as income.

The preview keeps all new card credits visible alongside the usual sample and skipped rows, so even late refunds can be categorized before import. Per-row category choices travel separately from `ImportReview` as an optional `row_categories` object (`{row_key: category_id}`; multipart form field for CSV, sibling JSON field for job commit) in that single preview or commit request. They are validated against the exact row identity and the caller's visible categories, are never written into `ImportReview`, `ImportReceipt`, staged `Extraction`, or any other storage, and only change the existing transaction category fields. Amounts, balances, and transfer pairing are untouched. SignCheck excludes duplicates, non-new/invalid/non-flow rows, and identified non-purchase credits from its flip warning, while still flagging reversed purchases.

## Consequences

- The `ingestion` package stays the neutral row shape; a new `extractor` concern sits beside it. The import service method `ImportCSV` is generalized to `ImportStatement(..., source)` so `source` ∈ {`csv`, `pdf`} (and the AI path tags provenance) is set correctly. `external_id` prefixing stays per-source for idempotent re-import.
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
