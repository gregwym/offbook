# ADR 0013: Position-Based Account Model

## Status
Proposed

## Context

The schema today (per [ADR-0002](0002-postgres-over-sqlite.md) and the M1/M6 designs in `docs/ARCHITECTURE.md`) models account value as a **two-shape compromise**:

- **Cash-like accounts** (`checking | savings | credit_card | loan | cash`) carry a scalar `accounts.balance NUMERIC(30,18)` denominated in `accounts.currency`. There is no representation of holdings — value *is* the scalar.
- **Investment-like accounts** (`investment | crypto`) carry holdings in a separate `investments` table — append-only snapshots with `ticker`, `quantity`, `cost_basis`, `market_value`, `snapshot_date`. The parent `accounts.balance` is *also* populated (by Plaid sync or manual entry), redundantly.

This works for the current product surface but fails to model how value actually composes:

1. **Multi-currency in one account is not representable.** A Schwab account holding $5,000 USD + €200 EUR + 10 AAPL shares can't be one `accounts` row — `currency` is singular and `balance` is scalar.
2. **Cash is not a first-class position.** Brokerage cash sleeves have no clean home. There's no FX layer — each account is valued in its own currency with no consistent reduction to a primary currency.
3. **No assets or prices tables.** `investments.market_value` is stored at snapshot time, coupling valuation to snapshot timing. We can't revalue historical positions, can't aggregate cross-account by asset, and have no FX history.
4. **Trades are invisible.** A buy/sell doesn't produce a `transactions` row — it appears as a delta between two `investments` snapshots. Trades can't be categorized, can't be seen in the transaction list, can't participate in budgets or AI context.
5. **`accounts.balance` is denormalized and ambiguous for brokerages** — conflates cash sleeve and sum of position market values into one number, kept honest only by Plaid sync.

The owner reframed the model in a v6 design discussion (May 2026):

1. Investment accounts hold multiple assets in one account.
2. Trades are transactions, just in different units.
3. Bank accounts are accounts with one asset (their denomination currency).
4. Cost basis is desirable but tax-lot precision is optional.
5. **Asset-level quantities are deterministic facts. Account-level values require conversion to the primary currency.**
6. Aggregates may be cached but never stored as facts — recompute from prices on demand.

This ADR locks the schema that follows from those principles.

## Decision

Introduce a unified position-based model. Quantities are facts; valuations are derived.

### 1. Three new tables

**`assets`** — every unit of value is a row here. Fiat currencies, equities, funds, crypto, bonds.

```sql
id                      BIGSERIAL PK
symbol                  TEXT NOT NULL              -- 'USD', 'EUR', 'AAPL', 'BTC', 'VTSAX'
kind                    TEXT NOT NULL CHECK (kind IN ('fiat','equity','fund','crypto','bond','commodity','other'))
display_name            TEXT
quote_currency_asset_id BIGINT NULL REFERENCES assets(id)  -- the fiat this asset is priced in; NULL for fiat itself
precision               SMALLINT NOT NULL DEFAULT 8        -- display precision (USD=2, BTC=8, AAPL=4)
created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
UNIQUE (symbol, kind)
```

Cash currencies (USD, EUR, JPY) are seeded rows. Crypto-as-money (BTC, ETH) too. Securities are inserted on first encounter (during Plaid sync or manual entry).

**`positions`** — current (account × asset) snapshot. Replaces `accounts.balance` for cash and `investments.{quantity,market_value}` for holdings.

```sql
id          BIGSERIAL PK
user_id     BIGINT NOT NULL REFERENCES users(id)
account_id  BIGINT NOT NULL REFERENCES accounts(id)
asset_id    BIGINT NOT NULL REFERENCES assets(id)
quantity    NUMERIC(30, 18) NOT NULL              -- FACT — never derived
cost_basis  NUMERIC(30, 18) NULL                  -- average-cost in user's primary currency; null = unknown
updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
deleted_at  TIMESTAMPTZ
UNIQUE (account_id, asset_id) WHERE deleted_at IS NULL
INDEX (user_id, account_id) WHERE deleted_at IS NULL
```

A bank account has exactly one row (asset_id = its denomination). A brokerage has many — one per holding plus one for the cash sleeve.

**`prices`** — append-only price/FX time series.

```sql
id             BIGSERIAL PK
asset_id       BIGINT NOT NULL REFERENCES assets(id)
quote_asset_id BIGINT NOT NULL REFERENCES assets(id)   -- always a fiat asset
as_of          TIMESTAMPTZ NOT NULL
price          NUMERIC(30, 18) NOT NULL
source         TEXT NOT NULL                            -- 'plaid' | 'yahoo' | 'ecb' | 'manual'
created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
INDEX (asset_id, quote_asset_id, as_of DESC)
```

FX: `(EUR, USD, 2026-05-24, 1.08, 'ecb')`. Securities: `(AAPL, USD, 2026-05-24T16:00Z, 189.42, 'plaid')`. "Latest-price-as-of-T in quote_asset" is a single indexed lookup.

### 2. Changes to existing tables

**`accounts`:**
- Drop `balance` (was a denormalization; now strictly derived from positions × prices).
- Add `primary_quote_asset_id BIGINT NOT NULL REFERENCES assets(id)` — the asset the user wants account-level rollups expressed in. Usually equals `users.primary_currency_asset_id` but can differ (e.g. a euro-domiciled account naturally rolls up in EUR).
- `account_type` shrinks in meaning: now a display hint ("brokerage UI vs checking UI"), not a data-shape switch. Schema-level shape is uniform — every account is a bag of positions.

**`transactions`:**
- Add `asset_id BIGINT NOT NULL REFERENCES assets(id)` — what's being moved.
- Reinterpret `amount` as "quantity of `asset_id`" (positive=in, negative=out).
- `currency` becomes derivable from `asset_id` and is dropped in a later phase (after backfill).
- Trades are represented as **two paired rows** linked by the existing `transfer_pair_id`. Example: buying 10 AAPL for $1,820 cash in a brokerage produces:
  - `(account=brokerage, asset_id=USD, amount=-1820.00, transfer_pair_id=X)`
  - `(account=brokerage, asset_id=AAPL, amount=+10, transfer_pair_id=X)`

**`users`:**
- Add `primary_currency_asset_id BIGINT NOT NULL REFERENCES assets(id)` — drives net worth, dashboard totals, AI context. Default USD; user-configurable.

### 3. Trades come from imports — the app never invents transactions

**Invariant:** the application never synthesizes transaction rows to explain a state delta. If Plaid returns a holdings snapshot that disagrees with our recorded positions, we update positions; we **do not** insert plausible trade rows to bridge the gap. This preserves the audit property that every transaction row corresponds to a real event in a real statement.

Consequences:
- Trade-pair generation is the import source's responsibility. Plaid's investment-transactions API already returns paired buy/sell events; CSV ingesters parse trades from statement rows; manual entry requires the user to enter both legs (or use a "record a trade" form that synthesizes the pair *from user input*, which is the user inventing them, not the app).
- Cost basis recomputation walks `transactions` where `asset_id != cash_sleeve_asset`. When trade history is absent (Plaid holdings-only mode, partial manual entry), `positions.cost_basis` may be null or import-provided. Null is honest; we don't backfill from nowhere.

### 4. Cost basis: average cost, stored in primary currency

Tax-lot precision (FIFO/LIFO/specific identification) is deferred. For now:

- `positions.cost_basis` is the running total cost basis using the **average-cost** method, denominated in the user's `primary_currency_asset_id`.
- On a buy: `cost_basis += price × qty × fx_to_primary` (using trade-date FX from `prices`).
- On a sell: `cost_basis -= (cost_basis / quantity_before) × qty_sold` (proportional reduction).
- Each inflow takes the first cost available (#1261): (a) the paired cash leg converted to primary at the trade date; (b) `transactions.total_cost`, filled by the owner on a single-sided inflow (including openings); (c) a stock split, which adds units and leaves the total cost unchanged; (d) an unpaired inflow under Income (vesting, rewards, share dividends) or under Investment Buys (employee purchases) at that day's close × quantity, or the latest close up to seven days before it; (e) otherwise the holding's cost is unknown until all of it is sold.
- Shares received and taken out on the same day pass through each other: the day's outflow consumes the day's newly received costed units first, so their cost comes and goes together whatever the row order.
- A cost the bank reported counts when it covers the units held exactly; otherwise the ledger's recomputed cost is used, if the ledger holds those same units. Of an award, the units held are the vested ones: unvested units have no cost and never hide the cost of the units owned (#1273). That also goes for a holding merged from several bank rows. Investments, the account page, MCP and after-tax net worth show that one result. Rebuilding positions never replaces a bank-reported cost.
- On corporate actions (splits, mergers): splits are recorded under Stock Splits as units only; other mergers remain a manual adjustment.

Promotion path: a future `tax_lots` table supersedes `positions.cost_basis` for users who opt in. Single-flag in user settings. Not blocking. The after-tax net worth view derives holding periods FIFO from the ledger without changing this average-cost basis (ADR-0063).

Why primary currency, not trade currency: it's what the user sees on the unrealized-G/L line, and it matches IRS treatment (basis in reporting currency at trade-date FX). The deterministic-quantity / derived-valuation split (constraint #5) is preserved — only `quantity` is a per-trade fact; `cost_basis` is derived at trade time and cached on the position.

### 5. Prices: three tiers, build the first two now

- **Tier 1 — manual entry.** User types prices on a position. Always available, offline, no API key. Removed on 2026-12-23, see [ADR-0014](0014-pluggable-price-providers.md#addendum-2026-12-23-no-entered-prices).
- **Tier 2 — Plaid-fed.** Back-compute price from Plaid investment-holdings `(institution_price, quantity)` on each sync; persist into `prices`. Already implicit in `investments.market_value` today.
- **Tier 3 — live feed.** Pluggable `PriceProvider` interface (Yahoo / Polygon / ECB / openexchangerates / CoinGecko). Deferred to a separate milestone.

Tier 1+2 ship with this refactor. Tier 3 lands later behind a single interface, mirroring the `AIProvider` pattern.

### 6. Aggregates are cached, never stored as facts

Per constraint #6, computed values (account balance in primary currency, household net worth, allocation percentages) live in **caches**, not fact tables. Implementation choices the schema doesn't constrain:

- In-memory caches at the service layer keyed by `(scope, period, asset, as_of)`.
- A future `account_value_cache` table if invalidation gets tricky.
- Aggregator output is already non-stored (computed on every request); this ADR doesn't change that.

The invariant: `positions` + `prices` are the only sources of truth. Drop the cache, recompute everything.

## Implementation Plan

Offbook has not shipped to production. There are no users to migrate and no
historical data to preserve. Implementation is therefore **a consolidated
refactor**, not a phased dual-representation rollout. Drop legacy columns
and switch all reads/writes in one coherent change. Dev databases are wiped
and re-seeded by re-running `make dev` against a fresh volume.

**Step 1 (#231, in flight) — Foundation tables and read-only repositories.**
Adds `assets`, `positions`, `prices` tables, seeds common assets, adds
`users.primary_currency_asset_id` and `accounts.primary_quote_asset_id`,
and exposes read-only repositories. Backfill logic and BEFORE-INSERT
triggers in this PR are scaffolding that the next step deletes — they
exist because the PR was authored before the pre-prod confirmation.

**Step 2 (M10a) — Schema completion + service switchover.** One migration
that:
- Drops `accounts.balance`, `investments.market_value`, `transactions.currency`.
- Drops the `investments` table (superseded by `positions` + `prices`).
- Drops the Phase-1 triggers and backfill remnants.
- Adds `transactions.asset_id NOT NULL REFERENCES assets(id)`.

Plus all service rewrites in the same PR:
- Plaid sync writes positions + prices, not balances/holdings.
- Investment service queries through positions; remove the snapshot model.
- Dashboard service computes via `positions × prices` (with FX where needed).
- Household aggregator gains `Allocation`, `NetWorthTrend`,
  `AccountSummaries` (closes the M9 #225 gap).

**Step 3 (M10b) — Trade ingestion.** Plaid investment-transactions API
produces paired-row trades; manual trade form ditto; cost-basis recompute
runs on every trade-affecting write. Smaller surface; isolated from the
schema completion to keep PR size manageable.

## Consequences

- `accounts` becomes uniform in shape — `account_type` is decorative. Adding new account types (HSA, escrow, retirement-by-tax-treatment) becomes trivial.
- Multi-currency accounts work naturally.
- Brokerage cash sleeves stop being a special case.
- Trades become first-class transactions; budgets, categorization rules, AI context, and household aggregation all see them.
- Allocation, net worth, unrealized G/L become deterministic functions of `(positions, prices, as_of)`. Bug surface drops because there's no second source of truth to keep in sync.
- Cost is real: schema completion + service rewrites + trade ingestion, plus an FX layer at the price service. Estimated effort: a milestone (M10) split into two PRs (schema/reads + trades).
- Tier 3 price providers, tax-lot precision, and FX-historical revaluation are deferred but unblocked by the schema.

## Alternatives Considered

- **Keep the two-shape model and add a `household_investments` aggregator method.** Cheapest. Solves M9 #225 without a refactor. Rejected because it leaves every other gap (multi-currency, cash sleeves, trade visibility, FX) unaddressed — paying for the refactor later is strictly more expensive than paying for it now once the rationale is locked.
- **One-row trades with a `consideration_asset_id` + `consideration_amount` column pair.** Rejected — half-built double-entry. Balance check is implicit, partial fills awkward, DRIP weird, transfer-pair semantics inconsistent across rows. The existing `transfer_pair_id` already supports the clean two-row form; adding consideration columns is a new foot-gun for no win.
- **App synthesizes trade rows from holdings deltas.** Rejected — violates the "app never invents transactions" invariant. Audit trail must reflect real events; "we inferred a sell because the share count went down" is a guess masquerading as fact.
- **Tax-lot tracking from day one.** Rejected for now. Average cost is sufficient for personal-finance accuracy; tax-lot precision is a separate opt-in user concern (and a separate UI). The promotion path (`tax_lots` table superseding `positions.cost_basis`) doesn't require schema changes here.
- **Store `cost_basis` in the trade currency, convert on display.** Rejected — every read path would need FX at render time, and the user's reporting currency view (the one that matches their tax return) would always be a derived value with rounding drift. Storing in primary currency at trade-time FX matches tax semantics and keeps reads simple.

## Follow-up

- **ADR-0014: Price provider interface (Tier 3).** Pluggable `PriceProvider` covering Yahoo/Polygon for equities, ECB/openexchangerates for FX, CoinGecko for crypto. Mirrors `AIProvider` pattern. Defer until at least one non-Plaid user asks for live prices.
- **ADR-0015: Tax-lot precision opt-in.** Defines `tax_lots` table, lot-selection method (FIFO/LIFO/spec ID), and the migration path from `positions.cost_basis` average-cost to tax-lot precision. Defer until a user needs it.
- **Cash sleeve in brokerage Plaid sync.** Plaid's investment-holdings endpoint reports cash as a position with `security.ticker_symbol = 'CUR:USD'` or similar. The M10a sync rewrite must handle this consistently with bank-account cash, not as a separate code path.

  **Implementation update ([#806](https://github.com/gregwym/offbook/pull/806)).** A Plaid cash holding with ticker `USD` or `CUR:USD` uses the same asset as deposits and trade cash when its ISO currency matches the account's fiat quote. The same rule applies to other matching currencies. A cash-equivalent flag alone does not qualify a holding. USDC stays separate.

  If the account has live transactions under the old `CUR:` symbol, moving its next report to the quote asset could create a second opening balance. Sync keeps the observation on the old asset and counts its value once when checking the portfolio total. A complete report covers both cash identifiers, so unrelated sold securities can still clear. Correcting historical account entries is a separate operation.

## Addendum (2026-12-23): what was paid and what it is worth are separate

A recorded trade used to save its price in `prices` as well, because stocks had
no quote source then. A mistyped purchase price then valued the holding, and
stayed after the trade was deleted.

- **What was paid** is the pair of ledger entries: the security and the cash. It
  gives the cost, and nothing else.
- **What a holding is worth** comes from `prices`: the bank connection, a
  [price source](0014-pluggable-price-providers.md) or a price the owner sets.

A trade never writes to `prices`, and a price never changes a cost. The one thing
cost reads from `prices` is the exchange rate of the trade date. A holding that
never had a daily price is marked as needing one, also right after a purchase.
See `TestTradePriceIsCostNotWorth`.

## Addendum (2026-12-24): a cost covers every unit or is unknown

Holdings show what they cost and what they gained since. Units that came without
a price, such as a transfer in or a reward, used to leave the cost of the bought
units in place, which made the gain look too large. Now:

- `positions.cost_basis` is the cost of all units held, from the bank's report or
  from recorded purchases. If some units came without a price, it is NULL until
  the holding is sold out.
- Saving a new quantity without a cost clears the old cost.
- A cost from the bank counts only when it is in the owner's primary currency and
  for as many units as the ledger holds. For other units, the recorded purchases
  give the cost if they cover every unit.
- A reported cost of 0 is a cost; one the bank leaves out is unknown.
- Undoing a trade puts the bank's cost back when the units are the same again.
- A holding the bank reports in several parts keeps the cost of each part in
  `plaid_holding_links.parts`, next to its quantity. The holding costs their sum,
  over the same parts its quantity counts. If one part has no cost, it is unknown.
- The API gives `cost` and `gain` in the account's currency, and only when that is
  the owner's primary currency.
