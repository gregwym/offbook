# ADR 0053: The history of an investment account

## Status

Accepted. It adds to the openings of [ADR 0017](0017-event-sourced-quantity.md) and [ADR 0024](0024-first-bank-report.md) and changes no ledger row.

## Context

A bank reports what an investment account holds today, and its trades of only some months back. The opening of a holding with trades is dated to the first of them. A holding without any trade gets its opening on the day it was first reported.

Net worth counts an asset from its first row. A brokerage connected in December, with trades since November, therefore showed cash and a few traded stocks in November and everything else in December. Net worth rose by the value of the whole portfolio on the day of the connection.

## Decision

**What was there all along counts from where the history starts.** The openings that a sync wrote count from the first activity in any investment account of that connection, or from their own date if that is earlier. This is worked out when a report is read (`openingDaysSQL`). The rows keep their dates, and an older trade that arrives later moves the start without another rule.

Three kinds of openings keep their own day: one the owner confirmed, one on an account without any bank activity, and a holding that was first reported at least a day after its account and has no trade. That last one did arrive later.

**The start of a history is no change in net worth.** Each point of the net worth report lists what accounts already held when their history started since the point before (`joined`), at the prices of the day before. A holding whose prices start later counts from its first price, even when its opening predates the report. Only units still held at the first priced close enter the comparison. A price after liquidation contributes nothing. For one that never had a price nothing can be compared, so no change is shown. The change over a period leaves it out and the page says so. This goes for every account, so a savings account or a house that is added by hand is no gain either.

**Awards that are not vested are not part of it.** What an opening holds in unvested awards counts neither on the days it covers nor in `joined`, by the rule of [ADR 0056](0056-vesting-evidence.md). The day of the connection therefore shows no jump.

**A shared balance stays one number.** In a household, what accounts that share only their balance already held is one sum across asset classes. It names no account, asset class or day. Only the total change can be compared when a shared opening is included.

## Alternatives

- *Move the dates of the openings.* The date of the first report is a fact of the ledger, and each older trade would mean moving them again.
- *Leave out the account until every holding has a date.* Then the known months of trades are not shown.
- *Take the units back to the first price.* Nothing says that they were held then.

## Consequences

A holding bought and reported without its trade, between the first known activity and the connection, shows some days too early. The bank gives no way to tell. The owner can set the date of the opening, and it then stays.

Prices are fetched for the days a holding now covers. Until they arrive, those days are marked as partial.

See `internal/service/dashboard_openings_test.go` and `TestPortfolioOpeningLocalDay`.
