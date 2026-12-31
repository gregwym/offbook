# ADR 0063: After-Tax Net Worth

## Status
Accepted (#1261)

## Context

The Net worth headline is the market value of what is held, less debts. Selling
the taxable holdings would owe tax on their gains, and taking money out of a
pre-tax retirement account would owe ordinary income tax. The owner asked for a
line under the headline that shows what would be left after those taxes.

## Decision

- Show an **After tax** line under Net worth, only for the personal book while
  viewing the current period. A past period and a household book do not show it,
  so a tax figure cannot be used to infer another member's gains.
- Definition: after-tax net worth = net worth − estimated tax, where estimated
  tax is what would be owed if every taxable holding were sold today and every
  tax-deferred retirement account were emptied today.
- **Cost and holding period.** Cost is the same average-cost basis every other
  screen uses (ADR-0013 §4, bank-reported when its units match). Holding period
  is derived FIFO from the ledger: the same-day received-and-disposed batches
  of the cost rules are taken out first; openings and lots without a date are
  long-term; splits keep the acquisition dates of the units they multiply. Each
  holding's gain is split between long-term and short-term units at its average
  cost per unit.
- **Rates are the owner's.** Two optional percentages on `user_settings`:
  long-term gains, and short-term gains and income. They are the combined
  federal and state rate, typed by the owner; Offbook ships no tax tables and
  does not guess a filing status. Nil means not set. When a rate the estimate
  depends on is missing, no number is given and the line says "Set tax rates";
  when the tax is zero regardless of rates, a number is still shown. Rates are
  edited and cleared only in the After tax detail.
- **Account tax treatment** on `accounts.tax_treatment`: `taxable` (default when
  null), `taxed_on_withdrawal` (401(k), traditional IRA) and `tax_free` (Roth,
  HSA). Only investment and crypto accounts have one. A connected account gets
  a clear treatment from the bank's subtype when it is first linked; a value
  the owner chose is never overwritten by a later sync.
- **Estimate.** In taxable accounts each non-cash holding contributes its gain
  (market value − cost) to the long-term or short-term pool. USD stablecoins
  and cash have no gain or loss. The two pools are added across all taxable
  accounts; a gain in one pool is offset by a loss in the other, and what
  remains is taxed at the rate of the side that is still positive (both
  positive: each at its own rate). When the combined result is not a gain, tax
  is zero and the excess loss is only listed. Taxed-on-withdrawal accounts add
  their positive market value × the short-term rate, ignoring cost. Tax-free
  accounts add nothing and their gains do not offset taxable gains. Loans,
  cards, and bank deposits do not affect the tax.
- Holdings, quantities and prices are the same ones the pre-tax net worth
  counts: hidden accounts stay hidden and unvested shares are left out (vested
  shares only enter holdings). When a taxable holding's cost is unknown, the
  rest is still estimated, the figure is marked partial, and the detail lists
  the holding and lets the owner fill the missing total cost on the inflow. An
  income or employee-purchase inflow with no close in its seven-day window is
  such an unknown-cost inflow and offers Total cost in the ordinary edit sheet
  too, while one priced by a close keeps the field hidden.
- MCP `reports.summary` carries the same estimate, completeness flag and
  unknown-cost list; settings and account treatment are readable and changeable
  through MCP.

## Not in scope

No built-in yearly or state rate tables; no tax already paid this year and no
capital-loss carryforward; no historical after-tax curve and no household
after-tax figure; no 10% early-withdrawal penalty, trading fees or home-sale
costs; no per-lot specific identification and no wash-sale adjustment.
