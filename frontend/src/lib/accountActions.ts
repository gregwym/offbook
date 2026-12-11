import type { Account } from '../types/account'

export function accountTransactionsHref(id: number): string {
  return `/accounts/${id}`
}

export function accountHoldingsHref(id: number): string {
  return `${accountTransactionsHref(id)}/holdings`
}

export function assetTransactionsHref(accountID: number, assetID: number): string {
  return `${accountHoldingsHref(accountID)}/${assetID}`
}

// isBrokerage mirrors backend service.brokerageAccountTypes — only these
// account shapes accept trades.
export function isBrokerage(a: Account): boolean {
  return a.account_type === 'investment' || a.account_type === 'crypto'
}

// canUpdateBalance: manual cash-style accounts only. Plaid accounts get their
// balance from sync (the backend refuses them), and a brokerage balance is
// positions × prices, not one number the user can type.
export function canUpdateBalance(a: Account): boolean {
  return !a.plaid_item_id && !a.plaid_account_id && !isBrokerage(a)
}
