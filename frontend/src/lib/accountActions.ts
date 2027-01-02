import type { Account } from '../types/account'

export function accountTransactionsHref(id: number): string {
  return `/accounts/${id}`
}

// A loan or fixed asset opens on Overview, so its ledger has its own tab;
// every other account's ledger is its home.
export function accountTransactionsTabHref(account: Pick<Account, 'id' | 'account_type'>): string {
  return account.account_type === 'loan' || account.account_type === 'fixed_asset'
    ? `/accounts/${account.id}/transactions`
    : `/accounts/${account.id}`
}

export function accountHoldingsHref(id: number): string {
  return `${accountTransactionsHref(id)}/holdings`
}

export function accountReconciliationHref(id: number): string {
  return `${accountTransactionsHref(id)}/reconciliation`
}

export function assetTransactionsHref(accountID: number, assetID: number): string {
  return `${accountHoldingsHref(accountID)}/${assetID}`
}

// isBrokerage mirrors model.IsPortfolioAccountType: these accounts hold
// securities and take trades.
export function isBrokerage(a: Account): boolean {
  return a.account_type === 'investment' || a.account_type === 'crypto'
}

// isFixedAsset mirrors model.Account's fixed_asset type (#1243): a home, car
// or other asset whose value the owner reports.
export function isFixedAsset(a: Pick<Account, 'account_type'>): boolean {
  return a.account_type === 'fixed_asset'
}

// canUpdateBalance: a brokerage balance is positions × prices, not one number
// the user can type. Every other account takes a reported balance, linked or not.
export function canUpdateBalance(a: Account): boolean {
  return !isBrokerage(a)
}
