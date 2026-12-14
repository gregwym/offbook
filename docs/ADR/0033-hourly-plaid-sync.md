# ADR 0033 · Hourly Plaid polling

Accepted for [#905](https://github.com/gregwym/offbook/issues/905). This replaces the daily interval and per-run jitter in [ADR 0021](0021-plaid-polling-sync.md).

## Context

When Plaid has no transactions ready at the first check, the daily job can leave the book empty until the following day. Simply reducing the interval would still add a random wait of up to 30 minutes on every pass. The runner also starts its ticker after the first pass finishes.

## Decision

Start the first pass three minutes after the runner starts. For this job only, start the hourly ticker when that pass begins. Remove the random wait. Keep the five-second pause between connections, the existing claims and product checks, and manual sync.

## Consequences

Polls run serially. A slow pass can delay a tick, and a restart resets the schedule. Instances started together can now poll together. The bank controls when new data becomes available. Polling uses the same reads and adds no paid refresh requests. See [scheduled jobs](../ops/scheduled-jobs.md).
