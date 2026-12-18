# ADR 0022: AI Transaction Auto-Categorization

Per-user provider consent and opt-in are superseded by [ADR 0037](0037-global-ai-use-cases.md); local rules, verdict evidence and commit boundaries still apply.


## Status
[ADR 0035](0035-category-patterns.md) supersedes the provider, payload, consent, cache identity, eligibility and confidence policy. Issue #977 retired the 24-hour daily classifier job in favor of a commit-driven background worker; the existing budget and batch configuration knobs remain.

Accepted (M14 / #366). [ADR 0034](0034-transaction-organization.md) updates the order, timing of cache reads and review eligibility in sections 2, 3 and 5.

## Context

Through M14's earlier issues (#363–#195), categorization is user rules
(`internal/service/categorization`) plus a static Plaid taxonomy lookup
(`plaid_category_map`, ADR unnumbered/#195). Neither covers the long tail:
a merchant string no rule matches and Plaid's `personal_finance_category`
can't map cleanly lands in `categorization_method='plaid_default'` (a weak
guess) or with `category_id IS NULL` (nothing at all). The M9 "Needs review"
banner (#228) already surfaces exactly this set — it just has nothing to
resolve it besides a manual click.

The Product Goal: transactions neither rules nor the Plaid taxonomy could
place get categorized by the user's configured AI provider, without the
user lifting a finger, and without AI ever outranking a human or rule
decision.

Offbook already has one AI capability beyond chat: `DocumentExtractor`
(ADR-0019) — a provider-pluggable capability with its own interface,
implemented per-provider in `internal/service/ai`, resolved per-user via
the settings-backed resolver pattern (ADR-0012). This ADR adds a second
capability, `Categorizer`, following the same shape.

## Decision

### 1. Capability interface lives in `service/categorization`, not `service/ai`

```go
// internal/service/categorization/categorizer.go
type Categorizer interface {
    Categorize(ctx context.Context, candidates []Candidate, options []CategoryOption) ([]Verdict, error)
    Name() string
}
```

Same cycle-avoidance rationale as `ingestion.Extractor` (ADR-0019 §1):
`internal/service/ai` already imports `internal/service` (for
`ContextBuilder`'s dashboard/budget/goal dependencies), and the top-level
`service` package needs to call a `Categorizer` from the batch-pass job —
so the interface can't live in `ai` without an import cycle. It lives next
to the rule engine it complements instead. `ai.ClaudeCategorizer` (new file
`claude_categorizer.go`) implements it, mirroring `claude_extractor.go`'s
single-shot Messages-API-call style (not streaming).

### 2. Resolution order: manual > rule > AI > plaid_default

Enforced structurally, not by a priority field:

- **manual** and **rule** are decided synchronously at write time (create,
  edit, Plaid sync drain) and are never revisited by this pass — the batch
  scan's WHERE clause only selects rows where `category_id IS NULL OR
  categorization_method = 'plaid_default'`. A manually-picked or
  rule-matched row is structurally invisible to the categorizer.
- **AI** runs after — a new `ai_eligible` scope on
  `TransactionRepository.ListForCategorizationScope` (already the bulk-scan
  primitive `CategorizationRuleService.Apply` uses) selects exactly that
  set, restricted to `kind = 'flow'` (trade legs / opening balances /
  adjustments have no merchant text and are out of scope for a spending
  categorizer).
- **plaid_default** is what a row keeps if AI declines (no confident
  verdict, no provider configured, or the instance budget is exhausted) — the
  row is unchanged, so it keeps surfacing in "Needs review" exactly as
  before this feature shipped.
- If the user later adds a **rule** that matches an AI-categorized row, the
  existing bulk-`Apply` re-categorize pass overwrites it — `Apply` already
  treats `categorization_method='ai'` the same as `'plaid_default'` (only
  `'manual'` is skipped), so rule-over-AI precedence needs no new code.

### 3. Commit-driven background worker replaces the daily job

The 24-hour daily classifier job is retired. Plaid's hourly polling stays unchanged. Changed rows committed by automatic or manual sync, imports (including staged AI imports), manual entry and investment history persist a deduplicated queue item in the same database transaction; a background worker wakes after commit and can also resume from storage without a browser when a wake-up is lost or the process restarts. Work is claimed one account at a time, retried at a due time after failures, and leaves interrupted items recoverable. Each account turn sends at most one paid batch before the least recently served account gets the next turn; a disabled account keeps its pending items without blocking enabled accounts, and tight daily budgets are shared across accounts. Empty syncs, duplicate notifications and the worker's own writes create no new work. Upgrades do not enqueue old ledger rows, and model/install switches leave unfinished items pending rather than rescanning the ledger. The one-time legacy handoff uses the old opt-in scope and latest cached verdict as the available last-processing evidence to adopt only unreviewed ordinary flows first committed after both boundaries; a completion marker makes it idempotent, and without evidence or with the switch off it records completion without guessing or rescanning. The retired daily job did not keep a run log for no-call passes, so no broader backlog is inferred.

The worker resolves the same global or legacy per-user target as Organize and calls the shared categorizer factory. A clear verdict for an existing non-transfer category at or above the configured threshold writes `category_id` and `categorization_method='ai'`, marks the row reviewed, and records the prior state in the existing undo run (`scope='auto'`) so the owner can correct the row or undo the latest run. Explicit manual decisions, rules, splits, hidden/restored rows, confirmed transfers and already-applied AI rows resolve locally without a model call. Ambiguous answers, omitted refs, transfer suggestions and new-category proposals leave the row unchanged for confirmation; no category is created automatically. A source/pending cancellation removes its queued work. A category rename, create or delete while a request is in flight invalidates that answer before it is cached or applied, and the next pass reclassifies under the latest taxonomy with a new cache key; apply also locks and verifies the target category snapshot. The worker records provenance and the guidance digest with saved verdicts.

### 4. Compact, single-account payloads with shared context

[ADR 0035](0035-category-patterns.md) and #977 supersede the original merchant-only candidate. Active Organize analysis and automatic processing send compact CSV tables to the provider, always within one account per batch, including the account's type, institution and currency, category tree, sanitized merchant and transaction names, representative descriptions, bank category details, direction, count, amount/date clues when available, and same-account statistics, confirmed examples, corrections and counter-examples. Same-account rows stay one account per batch but different uses of one merchant are kept separate by their transaction-name/description clue even when bank hints are identical or absent; only truly duplicate purposes collapse. Organize previews, full-reanalysis estimates, model requests, local scan rows and applied results all use that same separation. Earlier automatic predictions are labelled separately from user confirmation and never treated as confirmed answers. The worker uses the shared default guidance; full re-analysis may override guidance for that scan only. Local identifiers, account or transaction IDs, contact details, credentials, raw source payloads and another user's data never leave the server. The settings connectivity sample remains a fixed fictional check and never reads the ledger.

### 5. Confidence gate reuses the existing "Needs review" flow verbatim

There is no new confidence column on `transactions` and no new review UI.
A verdict below `AI_CATEGORIZE_CONFIDENCE_THRESHOLD` (default 0.6) is
**not written** to the row — it stays `category_id IS NULL` or
`categorization_method='plaid_default'`, i.e. exactly the state "Needs
review" (#228) already filters on. A verdict at or above threshold writes
`category_id` + `categorization_method='ai'` and is fully committed — it
does not need review, matching "no silent low-confidence commits" (a
confident AI verdict is not silent; it is exactly as committed as a rule
match).

### 6. Merchant → category verdict cache, one row per (user, merchant)

`ai_categorization_verdicts` (migration 000029): `UNIQUE (user_id,
merchant_key)`, upserted on every AI call. `merchant_key` is
`categorization.NormalizeMerchantKey(merchantName, descriptionClean)` —
uppercased, trimmed, `MerchantName` preferred over `DescriptionClean` (same
priority the rule engine and `openRuleFromTxn`'s rule-seeding already use).
Before calling the AI, the pass checks the cache first: a hit above
threshold writes the row for free (no API call, doesn't count against the
instance budget); a hit below threshold is skipped without a repeat API call
either (the merchant already has a known-poor verdict — retrying it daily
would just burn budget for the same answer). Only a cache **miss** goes
into an AI batch.

**Promote to rule** is frontend-only, no new backend endpoint: a new `GET
/api/v1/categorization-verdicts` lists the current user's cache, and the
Rules page seeds `RuleFormModal` from a cache entry's `merchant_key` +
`category_id` exactly the way `TransactionsPage.openRuleFromTxn` already
seeds it from a live transaction (`match_type: 'contains'`, priority = max
existing + 10). Once the user submits, it's a normal rule — nothing in the
cache tracks "promoted" state; a promoted merchant simply stops reaching
this pass at all, because the new rule intercepts it at scope-selection
time (§2).

### 7. Per-instance daily AI-call budget

`AI_CATEGORIZE_DAILY_BUDGET` (default 200 calls/day) caps actual `Categorize` batch calls per UTC day across every user and the background worker. Counts are kept in the persistent `classification_budget_days` table and incremented atomically immediately before a request leaves the process, so a process restart does not reset the day's used budget and concurrent workers cannot overspend it. At `AI_CATEGORIZE_BATCH_SIZE` = 20 candidates/call, the default budget bounds a day's automatic calls; the batch splitter also respects the compact prompt size and keeps each batch within one account. Each account gets at most one paid batch per turn in least-recently-served order, so a small remaining budget reaches multiple accounts instead of one account's backlog; disabled accounts are skipped for the rest of that pass while keeping their pending work. When the budget is exhausted, unfinished queue items remain pending and the next budget window resumes only those pending items; it never triggers a new full rescan. Every new day starts a fresh budget row.

### 8. Opt-in, mirroring `auto_price_refresh`

`user_settings.auto_categorize BOOLEAN NOT NULL DEFAULT FALSE` (migration
000029), same shape and same rationale as `auto_price_refresh` (ADR-0014
§3): background egress of the user's transaction merchant strings without
a per-request click is a stored-consent decision, not a default-on one.
Settings UI toggle mirrors `PriceSettingsSection` exactly.

## Rationale

- **Interface in `categorization`, impl in `ai`** — the only shape that
  doesn't create an import cycle given `ai` already depends on `service`.
- **Scope reuse (`ListForCategorizationScope` + a new case) over a new
  query path** — the exact same rows "Needs review" already tracks are the
  rows this pass should improve; reusing the query means the two features
  can never drift on what counts as "needs a category."
- **Batch job over an inline sync-path hook** — decouples AI latency/cost
  from the request that triggers a sync, and never touches the Plaid
  drain's existing DB-transaction structure (`SyncTransactions`'s Phase 2
  is already delicate; ADR-0011 covers its partial-success handling).
- **Verdict cache keyed by merchant, not by transaction** — the same
  merchant recurs across many transactions (subscriptions, regular
  grocery runs); paying for one AI call per merchant instead of per row is
  the entire cost story that makes a daily instance-wide budget viable.
- **No new confidence column** — a database column that exists only to
  gate one write path more of complexity than the existing plaid_default /
  uncategorized state already provides for the exact same purpose.

## Consequences

- A user with no AI provider configured (or who hasn't opted in via
  `auto_categorize`) sees no behavior change at all — rows keep landing in
  `plaid_default`/uncategorized exactly as before this ADR.
- Ollama and OpenAI-compatible categorization are explicitly deferred, same
  posture as `extractorResolver` for document extraction (ADR-0019 §6) —
  `nil` categorizer for those protocols, silently skipped by the batch
  pass (not an error).
- The instance budget is a static config value, not a per-instance UI-editable
  setting — acceptable for a first cut; if a self-hoster needs a different
  cap, `AI_CATEGORIZE_DAILY_BUDGET` is an env var like every other instance
  tuning knob in this codebase (`LOW_DISK_THRESHOLD_PCT`, etc.).
- `ai_categorization_verdicts` never soft-deletes and has no purge job — it
  is a bounded-size cache (one row per distinct merchant per user), not an
  audit trail; unlike `ingestion_jobs` it carries no large payload to
  reclaim.

## Out of Scope
- Re-categorizing rows already at `categorization_method` in {`manual`,
  `rule`}.
- AI-generated *rules* — only the user, via "promote to rule," turns a
  cache entry into a rule.
- Any change to the advisor chat surface (`ai.Service.SendMessage`) or the
  document extractor.
