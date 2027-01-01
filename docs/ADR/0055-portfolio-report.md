# ADR 0055: One report for all investment accounts

## Status

Accepted. It builds on the openings of [ADR 0053](0053-history-of-an-investment-account.md).

## Context

A person holds the same fund in several accounts and wants to know what all of them are worth, what they earned and what was only paid in. The account pages answer this for one account and only since purchase. Cost is often unknown: a bank reports it for some holdings, and coins that were moved in have none.

## Decision

**The books are replayed when the report is read.** `replay.run()` in `service/portfolio_replay.go` goes through the entries of the accounts day by day, from the close before the first day, and values the units with the prices the rest of the app uses. Nothing is stored. A corrected entry or a price that arrives later is in the next report.

**Start + net deposits + gain = end.** The gain is what is left when start and net deposits are taken from the end. It holds for the total, each point of the chart, each account and each holding, and needs no cost. Within the gain, dividends, interest, rewards and fees come from the category of the entry, and the market change is the rest.

**Net deposits are everything that is not earned.** Money and holdings that cross the edge of the chosen accounts count, at that day's price. A trade moves value from one holding to the other and is worth the money that was paid. In the net total equal amounts cancel out. Both directions remain visible in the gross totals. [ADR 0045](0045-one-connection-per-account.md) records no link between transfer rows, so this report never infers a pair from amount, asset and date. The report keeps changes in coverage and corrections in a separate `other` subtotal within that bridge. These affect neither actual deposits and withdrawals nor gain: a holding whose history starts later, a holding from its first price on, the unpriced leg of a trade, an adjustment, and a difference between what an account holds now and what its entries add up to.

**A stock split is no money.** Saved prices are those of the day, so a split changes the units and the price of a unit in opposite ways. Its units join the holding, and nothing counts as a deposit or a gain.

**A split counts from the day it took effect in the market (2026-12-28).** A broker can book the units some days before or after the price changed, and on the days between them the holding would seem to lose or gain most of its value. The source of the closes names that day, and `stock_splits` keeps it. Net worth, `balance_at` and this report count an entry in Stock Splits from the nearest market day of its asset within two weeks (`splitDaysSQL`), as they do for openings ([ADR 0053](0053-history-of-an-investment-account.md)). Two weeks is our own choice: more than booking takes, and far less than the time between two splits. The entry keeps its date and quantity, and what is held now stays. An entry without a market day that near counts from its own date. The day is never guessed from a jump in the price. Until the broker books a split that has taken effect, today's value still has the old units; once it does, those days are right too. See `TestPortfolio_SplitBookedOnAnotherDay`, `TestPortfolio_SplitWithoutAMarketDay` and `TestBalanceAt_SplitBookedLate`.

**The return is time-weighted.** Each day compares the close with the close before. What came in counts as there all day, and what left as there until the close. Deposits count at the open and withdrawals at the close, even on days with both. A holding first valued at the close joins the next day’s base. Its first valuation stays in the coverage subtotal and is subtracted from the close for that day’s return. With no comparable opening capital or deposits yet, the return remains unknown. The days are multiplied, and the result is not annualized. There is no return before the first positive priced investment, when there is a gain without a starting value or when the portfolio owes more than it holds.

**An account counts from the day its records start (2027-01-01).** The report covers the days that were asked for, from the first entry of any chosen account on. An account that comes in later with something it already held joins on that day. What it brought is a change in coverage, like a holding whose history starts later: it is in `other`, and neither a deposit nor a gain. The report names the account and the day (`joined`). Before, the period was the one all accounts had in common, so one newly connected account cut a year of everybody else down to a few days. See `TestPortfolio_LaterAccountAndUnexplained`.

**What is missing is said.** A holding without a price is listed with its units and left out of totals and return. The starting value uses only quotes available at the preceding close. A first quote on day one therefore appears as a change of coverage on day one.

**A household sees every shared account.** Holdings, gain and return cover all of them ([ADR 0065](0065-household-sharing-levels.md)). Single trades are listed only from the reader's own accounts and those another member made fully visible.

## Alternatives

- *Store daily values.* Each late price, corrected entry and new opening would mean writing them again.
- *A money-weighted return.* It answers how well the deposits were timed. People compare the time-weighted one with a fund.
- *Gain from cost.* Most coins and some funds have none, and a gain since purchase says nothing about this year. The page still shows it where the cost is known.
- *Withhold the return after an adjustment.* One small correction would hide the return of a whole year.

## Consequences

A dividend belongs to the cash it was paid in, because banks do not always say which holding paid it.

A long period reads every day. The prices of an asset are read once per report.

See `TestPortfolio_*` in `internal/service`.
