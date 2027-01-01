# ADR 0068: Money into fixed assets is its own flow

## Status

Accepted 2027-01-01 for [#1243](https://github.com/gregwym/offbook/issues/1243). Replaces the line of [ADR 0061](0061-loan-model.md) that shows principal paid only beside the spending total. Named assets (a home, a car) with their own value are the next step of the same issue.

## Context

A mortgage payment of 3,350 with 750 of principal took 3,350 out of checking, but Cash Flow showed 2,600 of spending and a Net that was 750 too high. The principal was a small line beside Spending and was missing from every chart. Subtracting it as a special case in each report would have to be repeated for a down payment, a car bought in cash, or a second loan.

## Decision

**Fixed assets are one group: the things someone owns together with the loans taken out for them.** Cash into the group is not spending. Paying principal moves cash into it; interest, escrow and fees stay spending.

**A loan says whether an asset is behind it**, in `accounts.unsecured`. False is the normal case, whether or not that asset has been added to Offbook. A loan with nothing behind it, such as a student loan, pays down debt instead. A new loan gets its value from its name and bank subtype, and the owner can change it in the account settings. Nothing about the flow is stored, so a change also moves past months.

**An asset that has not been added is the absence of a link, not a hidden account.** A placeholder account row would need a balance it does not have and an exception in net worth, sharing, account lists and exports.

**Reports return one list, `other_outflows`**, with a key, name, amount and completeness per kind: `fixed_assets` and `debt`. The report summary, each trend step, the Insights cash flow steps, the Net transaction list and the MCP cash flow view all carry it, and Net is income less spending less the list. The charts draw whatever is in the list. `principal_paid` stays as the line beside Spending.

- Savings rate does not change: money into assets or off a debt is saved.
- The list has no category, merchant or tag, so a report filtered by one leaves it out.
- An amount is negative when a lender adds more interest to what is owed than was paid. The flow chart then draws it coming in, as spending that took no cash.

**Migration 000115 is additive.** Up adds the column and marks existing loans named as student, tuition, education or personal loans. Down drops it; the payments and balances are untouched.

## Alternatives

- *Count principal as spending.* It would overstate spending and lower the savings rate for money that raises net worth.
- *Call every principal payment debt repayment until an asset is added.* A mortgage would read as plain debt although a home is behind it.

## Consequences

Net is lower than before in months with a loan payment, for past months too. Books without loan payments show the same figures and charts.

See `internal/service/other_outflows.go`, `internal/repository/principal_paid.go`, `internal/service/loan_payment_entries_test.go`, `TestMigration000115_UnsecuredLoans`, `frontend/src/lib/reportsCashFlow.ts` and `acceptance/transactions/fixed-assets.spec.ts`.
