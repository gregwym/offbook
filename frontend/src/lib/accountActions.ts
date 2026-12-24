import type { Account } from '../types/account'

export function accountTransactionsHref(id: number): string {
  return `/accounts/${id}`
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

// canUpdateBalance: a brokerage balance is positions × prices, not one number
// the user can type. Every other account takes a reported balance, linked or not.
export function canUpdateBalance(a: Account): boolean {
  return !isBrokerage(a)
}
