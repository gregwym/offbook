# ADR-0014: Pluggable Price & FX Providers

**Status:** Accepted

**Context date:** 2026-06-10

## Context

ADR-0013/ADR-0017 made every valuation a pure function of stored facts:
`value(t) = quantity_asof(t) × price_asof(t)`. Quantities flow from the
transaction ledger; prices flow from the `prices` time series. But the only
writers of `prices` are Plaid sync and statement import — so any asset not
covered by those (manually tracked equities and crypto, foreign-currency
cash needing FX) freezes at its last imported price. The valuation layer
correctly reports those positions unpriced (#282, #339), which makes
the gap *visible* — this ADR is about making it *rare*.

The deferral note in M10 reserved this ADR for "Pluggable Tier-3 price
provider (Yahoo, Polygon, ECB, CoinGecko)."

## Decision

### 1. Providers are a new seam: `internal/service/prices`

Mirror the `service/ai` provider pattern: a small interface, concrete
implementations per upstream source, a service that orchestrates them.

```go
type Provider interface {
    // Name doubles as the prices.source value ('coingecko', 'ecb', …).
    Name() string
    // Supports reports whether this provider can quote the asset at all.
    Supports(a model.Asset) bool
    // Fetch returns current observations for the supported assets, priced
    // in the quote asset. Unquotable assets are silently omitted from the
    // result — the caller treats them as skipped.
    Fetch(ctx context.Context, assets []model.Asset, quote model.Asset) ([]Quote, error)
}
```

Providers **only write `prices` rows** (via the orchestrating service).
They never touch `positions` or `transactions` — quantity remains
ledger-derived per ADR-0017. After a provider failure or gap, valuation keeps
the last known price and shows its date; it never coerces to $0 and never
blocks the request beyond reporting the error.

### 2. Refresh is user-initiated first, scheduled later

Phases (tracked in #338):

1. **Phase 1 — seam + CoinGecko + manual refresh.** `POST /prices/refresh`
   refreshes prices for the assets the *requesting user currently holds*
   (positions ≠ 0), in the user's primary currency. A "Refresh prices"
   button on Insights drives it. Crypto only (CoinGecko's free, keyless
   `/simple/price` endpoint).
2. **Phase 2 — FX.** Daily fiat reference rates (ECB or equivalent) so
   non-primary-currency cash prices into the user's primary currency.
3. **Phase 3 — scheduled refresh.** Periodic refresh for all held assets
   across users, respecting provider rate limits.

### 3. Egress and privacy

The [history addendum](#addendum-2026-12-12-historical-usd-crypto-prices-807) covers historical queries.

For current quotes, what leaves the box is **the symbol list only** — never quantities, never
amounts, never account metadata, never PII. In Phase 1 the egress is
strictly user-initiated: clicking "Refresh prices" *is* the consent, the
same model as choosing a cloud AI provider (ADR-0019's "locality is the
user's provider choice"). Phase 3's background refresh will require a
persistent opt-in setting before it ships.

A symbol list is still a fingerprint of the user's portfolio composition.
Providers requiring an API key (Polygon, etc.) tie that fingerprint to an
account and will be opt-in per provider with the key stored encrypted,
like the Claude API key. Keyless providers (CoinGecko, ECB) carry only
IP-level exposure.

### 4. Idempotency and provenance

`prices` is append-only with upsert-in-place on
`(asset_id, quote_asset_id, as_of, source)` — re-refreshing within the
same observation instant updates rather than duplicates, and provider
observations never collide with `plaid`/`manual`/import-sourced rows for
the same instant. `source` = `Provider.Name()` keeps every observation
attributable.

### 5. Symbol mapping is static and reviewable

CoinGecko keys quotes by its own coin IDs (`bitcoin`, not `BTC`). The
mapping ships as a small, code-reviewed table of major assets rather than
a runtime call to the (huge, ambiguous) `/coins/list` endpoint. A held
symbol outside the table is reported as *skipped* in the refresh result —
visible, not silent — and extending the table is a one-line PR.

## Alternatives considered

- **Price lookup at valuation time** (no stored series): breaks
  `price_asof(t)` history, couples every page load to third parties,
  and silently re-fingerprints the portfolio on every render. Rejected.
- **One mega-provider with internal routing:** the registry already *is*
  the router; per-source implementations keep failures, rate limits, and
  consent per provider.
- **Runtime symbol resolution via provider search APIs:** ambiguous
  (ticker collisions across exchanges/chains) and unreviewable. The
  static map trades coverage for correctness; skipped symbols are
  surfaced to the user.

## Consequences

- Net worth, allocation, and account balances stay current between
  imports for covered assets; the date of the oldest price is shown beside
  each total.
- Each new source is a small `Provider` implementation plus registry
  wiring — no changes to valuation or storage.
- The static symbol map is a maintenance surface; acceptable because
  misses are visible in the refresh result.

## Addendum (2026-10-02): equity/ETF provider (#372)

Picks the deferred Tier-3 equity source. Same seam, no changes to the
`Provider` interface or orchestration contract above — plus one fix the new
providers exposed.

### Providers

- **Stooq** (`internal/service/prices/stooq.go`) — keyless default. One CSV
  request (`/q/l/?s=...&f=sd2t2ohlcv&h&e=csv`) covers every held equity/fund
  symbol in a single call, batched the same way CoinGecko batches coin IDs.
  Ticker→provider-symbol mapping is a static transform (`<ticker>.us`,
  lowercased) rather than a lookup table — Stooq's US-listing convention is
  regular enough not to need one. Coverage is US-listed equities/ETFs/funds
  only; anything else is silently unsupported and surfaces as skipped.
- **AlphaVantage** (`internal/service/prices/alphavantage.go`) — keyed,
  opt-in reliability fallback for the same asset kinds, active only when
  `ALPHA_VANTAGE_API_KEY` is set. `GLOBAL_QUOTE` is one call per symbol, so a
  `Pause` (default 12s) keeps a multi-symbol `Fetch` inside the free tier's
  ~5 req/min ceiling. Registered after Stooq, so it only ever picks up
  symbols Stooq's pass didn't cover.

Both are US-only for now (Out of Scope in #372); non-US coverage is a future
provider, not a change to these two.

### Fix: provider errors no longer abort the whole refresh

The original `Service.RefreshForUser` loop returned immediately on the
first provider `Fetch` error, which would have taken CoinGecko/Frankfurter's
*already-fetched* results down with it the moment a flaky equity feed
errored (exactly the failure mode #372's acceptance criteria calls out:
a dead or rate-limited feed never errors
the whole refresh). The loop now logs a provider error, returns that
provider's assets to the pool (so a later provider may still cover them, or
they land in `Skipped`), and continues — matching how an unsupported/
unquotable asset already degraded. No provider contract changed; this was a
latent gap in the orchestration the first flaky-by-design provider exposed.

## Addendum (2026-12-12) Historical USD crypto prices (#807)

This extends [refresh](#2-refresh-is-user-initiated-first-scheduled-later),
[egress](#3-egress-and-privacy), provenance and mapping for historical prices only. Current quotes still
use the existing providers, including CoinGecko. Their current observations
cannot reconstruct past prices. Daily balances also need prices between
month ends, so storing only the final close of each month would leave gaps.

For USD books, manual refresh and the opted-in daily job use the requesting
user's ledger to find assets held or traded within the 36 calendar months
of the Net Worth chart, including assets since sold. Personal Insights
offers **Refresh prices** when the selected trend is incomplete even if
only cash remains. Reading the chart makes no provider request.

The [history client](../../backend/internal/service/prices/coinbase.go)
requests missing completed UTC days from Coinbase Exchange via
`GET https://api.exchange.coinbase.com/products/{pair}/candles`. It sends
only the USD pair of a coin in the book, calendar bounds and daily
granularity. A coin Coinbase does not list keeps its other prices. The IP and pair can reveal past holdings.
The bounds follow the chart calendar, independent of transaction dates.
A coin that an older record filed as a currency counts when it has a coin
name and a Plaid security leg.

A positive price already visible for the same pair and UTC day at insert
time takes precedence. Store closes at 23:59:59 UTC with source `coinbase`.
For missing USDC/USD days, use a local estimate of 1 with source
`coinbase_usdc_par`. This assumption sends no history request and leaves
the two assets distinct. Other missing closes remain gaps for a later
refresh. Historical valuation can still use an older observation.

## Addendum (2026-12-22): any price counts

Valuation used to ignore a price older than 7 days, so a quote feed that stopped
for a week removed whole holdings from net worth. No cutoff is right for every
asset: a private fund is priced once a quarter. The latest price on or before
the valuation date now counts whatever its age, in account balances, net worth,
allocation and the trend alike. The API returns the date of the oldest price
used and the pages show it. Only a holding that never had a price makes a total
partial. See `TestValue_OldPriceStillCounts` and
`TestAggregator_OldPriceStillCounts`.
