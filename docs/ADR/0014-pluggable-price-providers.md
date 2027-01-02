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
   (positions ≠ 0), in the user's primary currency. A "Refresh prices now"
   button in Settings → Market prices drives it. Crypto only (CoinGecko's free, keyless
   `/simple/price` endpoint).
2. **Phase 2 — FX.** Daily fiat reference rates (ECB or equivalent) so
   non-primary-currency cash prices into the user's primary currency.
3. **Phase 3 — scheduled refresh.** Periodic refresh for all held assets
   across users, respecting provider rate limits.

### 3. Egress and privacy

The [history addendum](#addendum-2026-12-12-historical-usd-crypto-prices-807) covers historical queries.

For current quotes, what leaves the box is **the symbol list only** — never quantities, never
amounts, never account metadata, never PII. In Phase 1 the egress is
strictly user-initiated: clicking "Refresh prices now" *is* the consent, the
same model as choosing a cloud AI provider (ADR-0019's "locality is the
user's provider choice"). Phase 3's background refresh needs a stored opt-in.
Prices are shared by everyone on the server, so it is one server setting: an
administrator turns it on, and it then covers what everyone holds.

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

### Provider

Stooq was the keyless default until it closed its quote endpoint in 2026. See
[the replacement](#addendum-2026-12-22-stock-quotes-come-from-alpha-vantage).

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

Replaced on 2026-12-23 by [daily closes for every holding](#addendum-2026-12-23-daily-closes-follow-the-ledger).

This extends [refresh](#2-refresh-is-user-initiated-first-scheduled-later),
[egress](#3-egress-and-privacy), provenance and mapping for historical prices only. Current quotes still
use the existing providers, including CoinGecko. Their current observations
cannot reconstruct past prices. Daily balances also need prices between
month ends, so storing only the final close of each month would leave gaps.

For USD books, manual refresh and the opted-in daily job use the requesting
user's ledger to find assets held or traded within the 36 calendar months
of the Net Worth chart, including assets since sold. **Settings → Market
prices** offers **Refresh prices now** for the reader's holdings, also when
only cash remains; Insights no longer shows it. Reading the chart makes no
provider request.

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
partial. See `TestValue_OldPriceStillCounts`.

## Addendum (2026-12-22): stock quotes come from Alpha Vantage

Since 2026-12-23 it only fills in what [Yahoo](#addendum-2026-12-23-yahoo-first-alpha-vantage-second)
did not return.

Quotes do not depend on where a holding came from: a bank connection that needs
signing in again stops new quantities, not new prices.
[AlphaVantage](../../backend/internal/service/prices/alphavantage.go) quotes US
stocks, ETFs and funds when the server has `ALPHA_VANTAGE_API_KEY`. Its free tier
allows one request per second and 25 per day, one symbol each. A refresh
therefore asks for the holdings with the oldest prices first and stops when the
daily allowance is used, keeping the quotes it already has. A book with more
than 25 such holdings is updated over several days. See
`TestRefreshForUser_DailyLimitRotatesOldestFirst`. The daily job covers everyone
who opted in at once, so the allowance goes to the oldest prices of the whole
household. See `TestScheduler_RunOnce_SharesADailyLimit`.

A quote names no currency, so only US listings are asked for. A symbol with an
exchange after the dot (`TSCO.LON`) or a holding recorded in another currency
keeps its last known price. A foreign stock saved under a bare ticker with no
currency still reads as the US listing of that ticker, as it did with Stooq.

Rejected: Yahoo has no public API and blocks automated clients. Stooq removed
its endpoint. Tiingo, Twelve Data and EODHD cost money for this use or restrict
display on their free tiers.

## Addendum (2026-12-23): Yahoo first, Alpha Vantage second

The owner chose Yahoo Finance as the first source for US stocks, ETFs and funds.
It needs no key and has no fixed daily allowance, so one refresh covers every
holding instead of rotating over days. This replaces its rejection above, which
overstated the problem: 36 common symbols came back in 20 seconds, each equal to
a second public source.

[Yahoo](../../backend/internal/service/prices/yahoo.go) reads the endpoint behind
Yahoo's own site. It is not a published API: it can limit requests or change, and
Yahoo's terms do not allow automated collection without permission. The owner
was shown both and chose it for this one household. It takes the place of the old
source in the refreshes that already exist: the daily one, the **Refresh prices now**
button in Settings and the assistant's refresh. When Yahoo refuses, the
refresh keeps the quotes it has and offers the rest to Alpha Vantage, if its key
is set. What neither returns keeps its last known price. The answer names its
currency, and anything but USD is ignored. See `yahoo_test.go`.

## Addendum (2026-12-23): daily closes follow the ledger

The owner asked for the previous day's close to be saved every night, for every
day since a holding was bought, and for the system to keep up whenever older
trades are added. This replaces the crypto history of 2026-12-12, which covered
only coins, only 36 months, and skipped each day that already had another quote.

- **What is needed comes from the ledger.** An asset needs a close for every
  trading day from its first entry until it was sold. [saveCloses](../../backend/internal/service/prices/history.go)
  asks for the whole range of every such asset once a day and adds what is new.
  That is one request per stock, and it fills any day a source left out earlier,
  also of an asset sold long ago, without having to know which days were trading
  days. Nothing records progress, so an older trade added by any route brings
  its own days.
- **When.** The background job runs every ten minutes. Once a day, from 09:00
  UTC, it does the full refresh, and the previous day then counts as closed: US
  funds have published and the UTC day of coins is over. Every other run only
  reads the ledger and asks a source when a holding now reaches back further.
  **Refresh prices now** in Settings does both at once.
- **Sources.** `prices.History` is a second small interface beside `Provider`:
  Yahoo for US stocks, ETFs and funds, Coinbase for coins, in USD. One Yahoo
  request returns the whole range of a symbol. A source gets the symbol and
  whole months, not the dates of the first trade or the sale.
- **As traded.** Yahoo restates past closes after a split, while the ledger keeps
  the shares held at the time, so the close is multiplied back
  (`TestYahoo_Closes`). The day of each split is saved in `stock_splits` with the
  closes, because a broker can book the units on another day
  ([ADR 0055](0055-portfolio-report.md)). Every full refresh reads them again, so
  assets that already have their closes get them too.
- **Which price counts for a day.** A close is stamped 23:59:59 UTC, so it
  outranks every quote seen during that day. A price from Plaid is dated by
  `institution_price_as_of`, not by the time of the sync, so Friday's price
  repeated on Sunday stays Friday's.
- **Failures.** One symbol a source fails on does not hold back the others. When
  Yahoo does not answer or limits requests, nothing more is asked of it until the
  next run. A day no source has keeps the last close before it.

See `TestScheduler_SavesClosesTheLedgerNeeds`.

Rejected: fetching when a trade is written, because every import, sync and edit
would need the call and a missed one would leave a silent gap.

## Addendum (2026-12-23): no entered prices

The owner decided that nobody types a price or an exchange rate in. Every price
comes from a source, so Set price, its route and its rule are gone. Prices
entered earlier stay as ordinary observations. A holding or currency no source
covers is named beside the partial total.

## Addendum (2027-01-01): prices cover what the household shares

The reports of a household count accounts of every member, while a refresh covered
only the holdings of the person who asked or opted in. A member who never opted in
left holdings without past closes, and the household report showed them as new money
on the first day with a price. Both refreshes now also cover the accounts that count
in the reports of that person's household (`SharedWith`, one lookup for everybody refreshed), the same
accounts whose holdings the household pages already show. The sources still get
only symbols and calendar windows, never a person, a quantity or an amount. An
account that is not shared is priced only for its owner. The answer of a refresh
still names only the holdings of the person who asked. See
`TestRefreshForUser_PricesWhatTheHouseholdShares`.
