# ADR 0068: Money into fixed assets is its own flow

## Status

Accepted 2027-01-01 for [#1243](https://github.com/gregwym/offbook/issues/1243). Replaces the line of [ADR 0061](0061-loan-model.md) that shows principal paid only beside the spending total. Batch 1 (#1349) gave principal into fixed assets its own flow. Batch 2 adds named fixed assets and links loans to them. The statement below that unlinked loans still reduce Cash as a negative Cash balance is replaced by #1357: liability accounts that are not linked to a fixed asset are shown as a separate negative **Debt** class, never as negative Cash.

## Context

A mortgage payment of 3,350 with 750 of principal took 3,350 out of checking, but Cash Flow showed 2,600 of spending and a Net that was 750 too high. The principal was a small line beside Spending and was missing from every chart. Subtracting it as a special case in each report would have to be repeated for a down payment, a car bought in cash, or a second loan.

Batch 1 called every loan with an asset behind it part of Fixed assets, whether or not that asset was in Offbook. That folds a home's value and its mortgage into one flow group, but it cannot show what the owner has, what they owe on it, or the equity between the two. A placeholder asset row would need a balance the owner never entered and exceptions in net worth, sharing, account lists and exports.

## Decision

**Fixed assets are one group: the things someone owns together with the loans taken out for them.** Cash into the group is not spending. Paying principal moves cash into it; interest, escrow and fees stay spending.

**A loan says whether an asset is behind it**, in `accounts.unsecured`. False is the normal case, whether or not that asset has been added to Offbook. A loan with nothing behind it, such as a student loan, pays down debt instead. A new loan gets its value from its name and bank subtype, and the owner can change it in the account settings. Nothing about the flow is stored, so a change also moves past months.

**An asset that has not been added is the absence of a link, not a hidden account.** A placeholder account row would need a balance it does not have and an exception in net worth, sharing, account lists and exports.

**A named asset is an account of type `fixed_asset`.** It has a name, an optional institution, a currency and an owner-entered value with the day it was reported. Accounts lists it in its own **Fixed assets** group before Loans. Its value changes through the existing balance update path, labelled **Update value**; the owner can pick a past day, and the report is stored as an opening balance or dated adjustment row on the account's ordinary balance history. Opening and adjustment rows never count as income, spending, Fixed assets flow or Net, so a new value moves only net worth and its curve. A report dated before later reports leaves each later report's own value alone and recomputes only the steps between them. There is no separate valuation table.

**A loan points at at most one named asset** through `accounts.fixed_asset_account_id`, and one asset can have several loans. Only the owner's own accounts can be linked, only a `fixed_asset` account can be the target, and only a `loan` can carry the pointer. `unsecured = true` means no asset and clears the pointer. The loan's **What the loan paid for** setting offers every added asset, **A home, car or other asset not added here** (`unsecured = false` with no pointer) and **No asset, such as a student loan** (`unsecured = true`); with no assets added it offers only the last two. Saving loan settings without choosing a new link keeps an existing link. A loan's flow group still follows `unsecured`, so attaching a loan to a newly added asset leaves past Fixed assets and Net as they were, while moving a loan from **No asset** to an asset moves its principal, past months included, from Debt repayment to Fixed assets. Deleting an asset clears its loans' points in the same transaction and undo puts them back; the ledger history stays.

**An asset's page shows what is owed on it and the equity above that.** It shows the current value, each attached loan with its amount owed, equity (value minus loans), the share of the value owed, and the value over time on the existing balance curve rendered like the loan curve (a date and amount can be read at each point). With no attached loans it shows only the value. Each loan opens its account page and the loan page links back to the asset. Values and loans in another currency convert with the existing exchange rates into the asset's currency; a missing rate marks the total incomplete and shows the loan amount as unknown instead of zero. Debt above the value gives negative equity and a share over 100%.

**Insights Asset allocation shows `Fixed assets` and `Debt` as their own classes (#1243, #1357).** Fixed assets is each asset's value minus the loans pointing at it; those loans are not deducted from Cash. Cash holds only fiat and stablecoins in non-liability accounts; an overdrawn checking account can still make Cash negative. Every credit card balance and every loan with no fixed asset in the same book is one negative Debt class at the end, hidden when there is no debt and no overpayment; a card overpayment stays in Debt as a positive amount. Linking a loan moves it from Debt into Fixed assets and unlinking moves it back, and the total net worth does not change with grouping. Shares and the segmented bar count owned classes only; Debt shows its amount and no share. Shared household views only see shared assets and shared loans: a shared loan whose asset stays private goes to Debt without exposing the asset's name or value, and an asset shared without its loan does not expose the loan. The earlier rule in this ADR that unlinked loans reduce Cash is replaced by this paragraph.

**Loans pointing at a hidden asset keep the hidden asset's name in loan settings and on the loan page** with a hidden badge, while the asset itself stays unreadable by normal reads like any hidden account. Other members never see a private asset through a shared loan.

**Fixed asset accounts hide actions that do not apply:** no Import, Record trade, bank connection, Reconciliation tab, import account choice, transfer pairing or Investments entry. Import reading and preview are unchanged.

**Reports return one list, `other_outflows`**, with a key, name, amount and completeness per kind: `fixed_assets` and `debt`. The report summary, each trend step, the Insights cash flow steps, the Net transaction list and the MCP cash flow view all carry it, and Net is income less spending less the list. The charts draw whatever is in the list. `principal_paid` stays as the line beside Spending.

- Savings rate does not change: money into assets or off a debt is saved.
- The list has no category, merchant or tag, so a report filtered by one leaves it out.
- An amount is negative when a lender adds more interest to what is owed than was paid. The flow chart then draws it coming in, as spending that took no cash.

**Migration 000116 is additive.** Up adds `fixed_asset` to the account type check and the nullable `fixed_asset_account_id` column (with a partial index) on `accounts`; no existing data changes. Down drops the index and column and restores the old type check. Any account already of type `fixed_asset` becomes `other`; its ledger rows remain, and loans that pointed at it lose the pointer and keep `unsecured = false`, which reads as an asset not added here.

## Alternatives

- *Count principal as spending.* It would overstate spending and lower the savings rate for money that raises net worth.
- *Call every principal payment debt repayment until an asset is added.* A mortgage would read as plain debt although a home is behind it.
- *Store asset valuations in a separate table.* The existing account balance history already carries dated value reports, the net worth curve and the balance update flow; a second store would have to duplicate reconciliation, history and deletion rules.
- *Count an asset's gross value in allocation and subtract its loan from Cash.* The loan would appear once as a Cash deduction and again as a liability against the asset, so allocation would not add up to net worth.

## Consequences

Net is lower than before in months with a loan payment, for past months too. Books without loan payments show the same figures and charts. Assets with no linked loan add their value to net worth and to Asset allocation's Fixed assets class; loans appear in Debt until they point at a fixed asset in the same book, then move into Fixed assets, leaving total net worth unchanged. Backdated value updates change the net worth curve from the report day to the next later report, and older pages that omit `fixed_asset_account_id` on save leave an existing link intact.

See `internal/service/fixed_asset.go`, `internal/service/account_balance_update.go`, `internal/service/other_outflows.go`, `internal/repository/principal_paid.go`, `internal/service/loan_payment_entries_test.go`, `TestMigration000115_UnsecuredLoans`, `TestFixedAsset_UpdateValuePastDateChangesOnlyNetWorth`, `TestMigration000116_FixedAssets`, `frontend/src/lib/reportsCashFlow.ts`, `frontend/src/components/accounts/FixedAssetPanel.tsx`, `acceptance/transactions/fixed-assets.spec.ts` and `acceptance/transactions/fixed-asset-accounts.spec.ts`.

See [ADR 0038](../ADR/0038-shared-category-catalog.md), `CategoryPicker.test.tsx` and `acceptance/transactions/category-picker-everywhere.spec.ts`.
