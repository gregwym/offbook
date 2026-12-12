# Daily Driver v1 acceptance scenario

[Goal #423](https://github.com/gregwym/offbook/issues/423) tracks this end-to-end outcome. Its [independent maturity certificate](EXPERIENCE-MATURITY-GATE.md) is separate from [per-PR checks and releases](../dev/agent-communication-protocol.md).

## Product outcome

A single user can sync or import a realistic month of financial activity, reconcile account balances and holdings, review/categorize transactions, see accurate spending and budgets, and inspect trustworthy net worth on desktop/mobile. Repeated syncing preserves manually curated data and does not duplicate money. Partial/missing market data is explicit instead of silently wrong.

**First deliver a reliable single-user daily driver.** Household sophistication, advanced forecasts, and perfect Monarch parity do not block this goal; keep existing multi-user privacy checks passing.

## Acceptance fixture (synthetic, incrementally build it)

At least 2 bank accounts, 1 credit card, 1 brokerage; 200+ realistic synthetic transactions; transfers, credit-card payments, refunds, split transactions, adjustments, pending→posted, duplicate statement upload, repeated cursor sync, user recategorization, trade holdings/cash and time-series prices/FX, including stale/missing inputs. Include mobile-width browser runs.

This is a target fixture, not a claim that tests already exist.

## Outcome gates

1. Cold start -> import/sandbox sync -> transaction review/categorize/split -> category spending -> monthly budget -> historical net worth, with automated desktop/mobile journey tests.
2. Retries and resyncs are idempotent; pending→posted, account corrections, manual edits and duplicates preserve exactly-once financial effects.
3. Transfers, credit-card payments, refunds, fees, splits and investments do not pollute spending or produce inconsistent net worth. Use exact decimal totals.
4. Reconciliation visibly explains balance discrepancies, and partial/stale price coverage is flagged, not valued at zero without explanation.
5. Month-level spending, budget actuals, and asset balances are internally consistent against fixtures.
6. Existing CI/invariants are green; independent QA and product-experience critic check actual desktop/mobile complete user journeys against dated Monarch references on the final SHA. Every applicable UX maturity dimension scores >=3 with linked evidence; no unresolved P0/P1 or core-journey P2 UX/polish bugs.
