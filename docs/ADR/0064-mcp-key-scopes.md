# ADR 0064: Scoped, read-only assistant keys

## Status

Accepted for [#1272](https://github.com/gregwym/offbook/issues/1272). Extends [ADR 0042](0042-one-change-path.md) and [ADR 0060](0060-named-assistant-keys.md): a key can now be Full access (what every key was before) or Limited (read-only, scoped by book × data category). [ADR 0066](0066-debug-key.md) adds Debug, for administrators.

## Context

A key used to be all or nothing: any key could read every view for all books and call `change`, `undo` and `refresh`. An assistant that only needs totals or a budget should not see every transaction, account name, holding or receipt, and should not be able to write.

Commercial APIs split read from write and grant data categories separately. The owner asked for the same split: grant a personal assistant (PA) Mine or Household access, one category at a time, with read-only limited keys.

## Decision

**Two kinds of key.** Full access is a key with no scopes; it behaves exactly as before. Limited is read-only and carries a non-empty list of `"<book>:<category>"` strings in `mcp_keys.scopes` (nullable `TEXT[]`, `CHECK` non-empty). Books are `personal` and `household`. Scopes are granted per category, and the store already uses a string format so a later write scope can be added without another migration.

**Categories live on views.** Every view declares its category (or `always` for catalogues and display settings) and whether it can read the household book. A test fails when a view has no category or drifts from the table:

| Category | Views | Books |
|---|---|---|
| Totals | `reports.summary`, `reports.net_worth`, `reports.cash_flow`, `reports.allocation` | personal, household |
| Accounts | `accounts`, `account`, `balance_at`, `loan`, `account_shares`, `household`, `reports.accounts` | personal; household only `reports.accounts` and `household` |
| Spending | `reports.spending`, `reports.category_trend`, `reports.merchants`, `reports.recurring` | personal, household |
| Transactions | `transactions`, `transaction`, `tags`, `category_usage`, `rules`, `suggestions`, `improvements` | personal |
| Investments | `positions`, `prices`, `reports.portfolio`, `reports.portfolio_activity`, `reports.trades` | personal; household only `reports.*` |
| Budgets | `budgets`, `budgets.*`, `savings_goals`, `savings_goals.contributions` | personal, household |
| Source records | `reconciliation`, `bank.*`, `sync.*`, `imports`, `imports.*`, `records`, `record`, `receipts`, `receipt`, `deleted.*`, `advisor.*` | personal |
| always | `categories`, `assets`, `settings` | every key |

`household` and `advisor.threads` are special cases: `household` takes the Accounts grant of either book; `advisor.threads` keeps its `shared` input but Source records has no household grant.

**Limited keys only get `read`.** The MCP server builds a server per request; for a limited key it registers only read-only tools. A cached client calling `change`, `undo` or `refresh` gets an unknown-tool refusal and nothing changes. `read` without a view lists only readable views, and appends which book(s) the key can read to each view that takes `shared`.

**Refusals are explicit.** A missing grant returns an input error naming the category, the book and `Settings → AI assistant access`. A household-only key never falls back to the personal book: calling a shared view without `shared: true` says to add it. Editing a key's scopes takes effect on the next call with the same key.

**One category cannot leak through another.** The rules live with the views and the read tool:

- Without Investments: `account`, `accounts` and `balance_at` omit positions, holding sources, gain, unpriced asset names, `holdings_notice` and `vesting_reason`; `transactions`, `transaction`, `tags`, `category_usage`, `suggestions` and `improvements` leave out investment accounts and non-cash assets, including totals, search and `spend_total`; `reports.summary` omits `net_worth_unpriced` while keeping `net_worth_complete` and counts only cash rows in `transaction_count`; `reports.net_worth` joined entries omit `kind`.
- Without Accounts: transactions still carry `account_name` (not a balance); `reports.net_worth` joined entries omit `account_id` and `name`; `reports.portfolio` omits its account list and account ids.
- Without Spending: `reports.summary` omits `by_category`.
- Without Budgets: `category_usage` omits the budget count and `improvements` omits budget moves and the merged-category budget count.
- Without Investments, `reports.summary.after_tax` keeps only `currency`, `net_worth`, `estimated_tax`, `after_tax`, `needs_rates` and `complete`; `settings.preferences` omits both tax rates; accounts omit `tax_treatment`. With Investments these fields and the after-tax holdings/unknown-cost lists, gains, rates and taxed amounts are returned in full.
- Household reads still follow [ADR 0044](0044-one-book.md) and [ADR 0065](0065-household-sharing-levels.md): a reports-only share counts in every shared total and shows in `reports.accounts`, never its holdings, trades, merchants or transactions; a fully readable share may name them. The web Accounts and Transactions household views (#1360) read `Book.Balances` and `Book.Listed` through the ordinary `scope=household` web endpoints; this does not widen MCP keys. Household transactions remain outside MCP, and `household:transactions` is still refused; fixed asset links on another member's unshared asset are omitted from those web rows as well.

Fields are removed from the MCP result by mapping its JSON in `internal/mcptools`; the web API structs are unchanged.

**API.** `POST /me/mcp-keys` requires `full_access: true` or a non-empty `scopes` list; neither, both, an unknown scope or `household:transactions` / `household:source_records` is refused with 400. `PATCH /me/mcp-keys/:id` changes the same key's access. A Full access key may be converted and back without changing its secret. `GET /me/mcp-keys` returns `scopes` (empty for Full access).

**Settings.** Creating a key defaults to Limited with only Mine Totals checked. The seven-row table has Mine and Household columns (Household only for people in a household); Transactions and Source records show `—` for Household. Each key shows a scope summary and has Edit (Save / Cancel) beside Revoke. Existing keys remain Full access.

**Migration 000110** adds the nullable column. Its down migration deletes limited keys before dropping the column, because an older build would treat them as Full access.

## Alternatives

- *One personal/household/both flag plus shared categories.* Rejected: Mine and Household must be chosen separately.
- *Write scopes by category now.* Rejected for this change: the owner asked for viewing. Receipts and undo have per-row ownership that write scopes would have to unwind first.
- *Presets or a separate refresh switch.* Rejected: seven checkboxes are short enough; limited keys never refresh, and the hourly sync keeps running.
- *Gate bank live reads behind refresh.* Rejected: they are read-only and belong to Source records.

## Consequences

- Rollback of a limited key is not safe by downgrading the binary: revoke limited keys first, or roll forward.
- Adding a view without a category fails `TestEveryViewDeclaresCategory`; granting a new category needs a UI row and the backend constants in `internal/mcpscope`.
- Full access keys and existing integrations keep every behavior.

See `internal/mcpscope`, `internal/mcptools/access.go`, `internal/mcptools/restrict.go`, `TestLimitedKeyScopeMatrix`, `TestLimitedKeyDataIsolation`, `TestLimitedKeyRefusesWrites`, `TestLimitedKeyScopeChangesTakeEffect`, `TestMigration000110_KeyScopes`, `TestLimitedKeyAfterTaxSummary`, `TestLimitedKeySettingsTaxRates`, `TestLimitedKeyAccountHidesHoldingsNotices`, `TestLimitedKeyImprovementsHideBudgets`, `MCPKeySection.test.tsx` and `acceptance/settings/mcp-keys.spec.ts`.
