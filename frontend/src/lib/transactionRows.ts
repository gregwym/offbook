import type { Account } from '../types/account'
import type { Asset } from '../types/asset'
import type { Category } from '../types/category'
import type { Transaction } from '../types/transaction'

export function effectiveDecimals(amount: string): number {
  return amount.trim().split('.')[1]?.replace(/0+$/, '').length ?? 0
}

// Rows without an asset id predate the per-asset backfill and stay in the
// account's cash currency. Once an account is known, its primary quote asset
// is the only cash unit; any other known asset is a security quantity, even
// before its symbol arrives from the catalog.
export function isCashUnit(assetID: number | null | undefined, asset: Asset | undefined, account: Account | undefined): boolean {
  if (!(typeof assetID === 'number' && assetID > 0)) return true
  if (account?.primary_quote_asset_id != null) return assetID === account.primary_quote_asset_id
  return asset?.kind === 'fiat'
}

// tradeLeg names one side of a trade and says how to print its amount.
export function tradeLeg(leg: Transaction, asset?: Asset, account?: Account) {
  const isCash = isCashUnit(leg.asset_id, asset, account)
  const symbol = asset?.symbol ?? (isCash ? account?.currency : undefined) ?? '—'
  const decimals = effectiveDecimals(leg.amount)
  const direction = !/[1-9]/.test(leg.amount) ? 'unchanged' : leg.amount.trim().startsWith('-') ? 'out' : 'in'
  return {
    name: `${symbol} ${direction}`,
    symbol,
    digits: isCash ? Math.max(asset?.precision ?? 2, decimals) : decimals,
  }
}

// tradePartners pairs the two sides of each trade. A partner outside this page
// comes with the row.
export function tradePartners(transactions: Transaction[]): Map<number, Transaction> {
  const byID = mapByID(transactions)
  const partners = new Map<number, Transaction>()
  for (const t of transactions) {
    if (t.kind !== 'trade_leg' || t.transfer_pair_id == null) continue
    const partner = t.trade_partner ?? byID.get(t.transfer_pair_id)
    if (partner?.kind === 'trade_leg' && partner.transfer_pair_id === t.id &&
        partner.account_id === t.account_id && partner.asset_id !== t.asset_id &&
        partner.transaction_date === t.transaction_date) {
      partners.set(t.id, partner)
    }
  }
  return partners
}

// Trade is a pair with its two sides told apart.
export type Trade = { security: Transaction; cash: Transaction }

export function tradeSides(a: Transaction, b: Transaction, account?: Account): Trade {
  const cashID = account?.primary_quote_asset_id
  return a.asset_id === cashID && b.asset_id !== cashID ? { security: b, cash: a } : { security: a, cash: b }
}

// tradeTitle names a trade after its security. Two securities, or none, make
// it just a trade.
export function tradeTitle({ security }: Trade, asset: Asset | undefined): string {
  if (!asset || asset.kind === 'fiat' || !/[1-9]/.test(security.amount)) return 'Trade'
  return `${security.amount.trim().startsWith('-') ? 'Sell' : 'Buy'} ${asset.symbol}`
}

const uncountedSlugs = new Set(['transfer', 'investments', 'fixed-assets', 'investment-buys', 'investment-sells', 'stock-splits'])

// uncounted: an unsplit row filed as a transfer or a trade (#461) is already
// left out of spending, income and budgets.
export function uncounted(tx: Transaction, category: Category | undefined): boolean {
  return (tx.splits?.length ?? 0) === 0 && uncountedSlugs.has(category?.slug ?? '')
}

export function mapByID<T extends { id: number }>(items: T[]): Map<number, T> {
  return new Map(items.map((item) => [item.id, item]))
}

export function transactionCount(n: number): string {
  return `${n} transaction${n === 1 ? '' : 's'}`
}
