# ADR 0053: The history of an investment account

## Status

Accepted. It adds to the openings of [ADR 0017](0017-event-sourced-quantity.md) and [ADR 0024](0024-first-bank-report.md) and changes no ledger row.

## Context

A bank reports what an investment account holds today, and its trades of only some months back. The opening of a holding with trades is dated to the first of them. A holding without any trade gets its opening on the day it was first reported.

Net worth counts an asset from its first row. A brokerage connected in December, with trades since November, therefore showed cash and a few traded stocks in November and everything else in December. Net worth rose by the value of the whole portfolio on the day of the connection.

## Decision

**What was there all along counts from where the history starts.** The openings that a sync wrote count from the first activity in any investment account of that connection, or from their own date if that is earlier. An imported file (CSV, PDF or photo) with an earlier entry in the same account also starts its history earlier; another account of the same connection keeps its own start, and an entry added by hand does not count. This is worked out when a report is read (`openingDaysSQL`). The rows keep their dates, and an older trade or import that arrives later moves the start without another rule.

**Cash openings count when the money arrived.** A source can report a buy without reporting the deposit from the bank that paid for it. The missing cash then turns into a cash opening, which used to count from the start of history. When a positive fiat cash opening of a linked investment or crypto account has evidence of this—a buy that the account could not pay without the opening, and a same-amount transfer out of the same currency in another shown account of the same person within `unmatchedTransferWindowDays`, without a matching inflow elsewhere—the opening is split at read time (`ruleAPieces`). Each matched part arrives on the bank outflow day and is capped by the opening left. The rest arrives on the day a later buy could not be paid, in date order, by the amount short. Any remainder still counts from the history start. Each transfer matches one buy, and the pieces always add up to the opening, so current balances stay the same. Before a matched bank outflow the account cash can be temporarily negative. An opening with no such evidence keeps counting from the history start.

**The units of a split count from the split (2027-01-01).** The sync works an opening out backwards, from what the bank reports today less the trades it lists. Some banks never list a stock split, and its units then sit in the opening as if they had been there from the start, each worth the price before the split. The source of the daily closes names the day and the ratio of a split, and `stock_splits` keeps both. `openingSplitPieces` goes back from the first report, split by split, to the units held before each one. What the split added counts from its day, as a split and not as a deposit, and the rest from the start as before. The pieces add up to the opening, so what is held now stays, and the row itself does not change. It does so also for a holding first reported some days after its account. This leaves alone an opening the owner confirmed, a split that the account has an entry for within two weeks, a split on or after the day of the report, trades that do not fit the ratio (a bank that restates them in new units), and a ratio with no side of 20 or less, which is how a spin-off is published. A real split such as 25 for 24 stays in the opening too: the two look the same. A split from before the ratio was kept is read again by the next price refresh. See `TestPortfolio_OpeningHoldsTheUnitsOfASplit`.

An investment report counts the later cash pieces as net deposits on their arrival day, not as gain. The `joined` list of net worth only names pieces present on the history's first day, not later arrivals.

Three kinds of openings keep their own day: one the owner confirmed, one on an account without any bank activity, and a holding that was first reported at least a day after its account and has no trade. That last one did arrive later.

**The start of a history is shown as a change in net worth, with a warning.** Each point of the net worth report lists what accounts already held when their history started since the point before (`joined`), at the prices of the day before. A holding whose prices start later counts from its first price, even when its opening predates the report. Only units still held at the first priced close enter the comparison. A price after liquidation contributes nothing. The change over a period is the end total minus the start total shown on the chart, and the percentage is that change divided by the start total (hidden when the start is zero). An account that starts inside the period therefore adds its opening balance to the change, so the page says history is incomplete: the gain or loss may include balances added when the account's history began. The details keep the accounts, their start dates and values then. A holding that never had a price has no value then, but complete totals on both sides can still be compared. No history warning means only that no account starts inside these days; it does not promise that older history is complete. This goes for every account, so a savings account or a house that is added by hand is flagged too.

**Awards that are not vested are not part of it.** What an opening holds in unvested awards counts neither on the days it covers nor in `joined`, by the rule of [ADR 0056](0056-vesting-evidence.md). The day of the connection therefore shows no jump.

**A shared balance stays one number.** In a household, what accounts that share only their balance already held is one sum across asset classes. It names no account, asset class or day. The page compares the visible totals at both ends, including the by-class totals it shows, without subtracting the shared opening or revealing private details.

## Alternatives

- *Move the dates of the openings.* The date of the first report is a fact of the ledger, and each older trade would mean moving them again.
- *Leave out the account until every holding has a date.* Then the known months of trades are not shown.
- *Take the units back to the first price.* Nothing says that they were held then.

## Consequences

A holding bought and reported without its trade, between the first known activity and the connection, shows some days too early. The bank gives no way to tell. The owner can set the date of the opening, and it then stays.

Prices are fetched for the days a holding now covers. Until they arrive, those days are marked as partial.

See `internal/service/dashboard_openings_test.go` and `TestPortfolioOpeningLocalDay`.
