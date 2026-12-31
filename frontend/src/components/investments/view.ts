import type { PortfolioQuery } from '../../api/portfolio'
import type { Panels } from '../../hooks/usePanels'
import { addDecimal, subDecimal } from '../../lib/decimal'
import { num, quantityText } from '../../lib/money'
import { rangeLabel } from '../../lib/month'
import { addDays } from '../../lib/period'
import { splitVesting } from '../../lib/vesting'
import { ASSET_KINDS, assetKindLabel } from '../../types/asset'
import type { Portfolio, PortfolioAccount, PortfolioActivity, PortfolioGain, PortfolioHolding } from '../../types/portfolio'
import type { Scope } from '../../types/scope'
import { SERIES } from '../charts/style'

// PortfolioView is what the cards and the details of the page show.
export type PortfolioView = {
  scope: Scope
  report: Portfolio
  // What the report was asked for, with its real first day.
  query: PortfolioQuery & { from: string }
  panels: Panels
}

export const spanLabel = ({ from, to }: { from: string; to: string }) => rangeLabel(from, addDays(to, 1))

// scopeName says whose figures these are: one account, or all.
export function scopeName({ accounts }: Portfolio, accountID?: number): string {
  return accounts.find((a) => a.account_id === accountID)?.name ?? 'All accounts'
}

export const accountName = ({ accounts }: Portfolio, id: number) => accounts.find((a) => a.account_id === id)?.name ?? `Account ${id}`

// isMoney is the report's own currency: it has no price and no gain on a cost.
export const isMoney = (h: Pick<PortfolioHolding, 'symbol' | 'kind'>, { currency }: Portfolio) => h.kind === 'fiat' && h.symbol === currency

// held is what is owned. awards are the units of stock plans that are not, so
// the portfolio does not count them.
export const held = ({ holdings }: Portfolio) => holdings.filter((h) => num(splitVesting(h).owned) !== 0)
export const awards = ({ holdings }: Portfolio) => holdings.flatMap((h) => splitVesting(h).awards.map((award) => ({ holding: h, award })))
export const sold = ({ holdings }: Portfolio) => holdings.filter((h) => num(h.quantity) === 0)

// The same class has the same color in every card.
const KIND_COLORS: Record<string, string> = { fund: SERIES[0], equity: SERIES[1], crypto: SERIES[2], commodity: SERIES[3], other: SERIES[3], bond: SERIES[4], fiat: SERIES[5] }
export const kindColor = (kind: string) => KIND_COLORS[kind] ?? SERIES[3]

export function unitsText({ kind, symbol }: Pick<PortfolioHolding, 'kind' | 'symbol'>, quantity: string): string {
  const unit = kind === 'equity' || kind === 'fund' ? (Math.abs(num(quantity)) === 1 ? 'share' : 'shares') : symbol
  return `${quantityText(quantity)} ${unit}`
}

export const incomeOf = (g: Pick<PortfolioGain, 'dividends' | 'interest' | 'rewards'>) => addDecimal(addDecimal(g.dividends, g.interest), g.rewards)

// sinceBought is how far a holding is from what it cost, if that is known.
export const sinceBought = (h: Pick<PortfolioHolding, 'value' | 'cost'>) => (h.value != null && h.cost != null ? subDecimal(h.value, h.cost) : null)

export const GROUPS = [
  { value: 'class', label: 'Class', caption: 'Asset classes', one: 'Asset class' },
  { value: 'account', label: 'Account', caption: 'Accounts', one: 'Account' },
  { value: 'holding', label: 'Holding', caption: 'Holdings', one: 'Holding' },
] as const
export type GroupBy = (typeof GROUPS)[number]['value']

// A part of the portfolio. `id` is an asset class, an account or an asset.
export type Group = { by: GroupBy; id: string; name: string; value: string; color?: string }

// groupsOf divides the priced portfolio, largest part first.
export function groupsOf(report: Portfolio, by: GroupBy): Group[] {
  const priced = held(report).filter((h) => h.value != null)
  const groups: Group[] = by === 'class'
    ? ASSET_KINDS.map((kind) => {
      const parts = priced.filter((h) => h.kind === kind)
      return { by, id: kind, name: assetKindLabel(kind), color: kindColor(kind), value: parts.reduce((sum, h) => addDecimal(sum, h.value!), '0'), parts: parts.length }
    }).filter((g) => g.parts > 0)
    : by === 'account'
      ? selected(report).map((a) => ({ by, id: String(a.account_id), name: a.name, value: a.end }))
      : priced.map((h) => ({ by, id: String(h.asset_id), name: h.symbol, value: h.value! }))
  return groups.filter((g) => num(g.value) !== 0).sort((a, b) => num(b.value) - num(a.value))
}

export const selected = ({ accounts }: Portfolio): PortfolioAccount[] => accounts.filter((a) => a.selected)
// Accounts shared for reports only count in every total; their holdings,
// activity and per-account returns are not listed.
export const reportsOnlyAccounts = ({ accounts }: Portfolio): PortfolioAccount[] => accounts.filter((a) => a.visibility === 'reports_only')

// entryTitle names an entry by what it did.
export function entryTitle(e: PortfolioActivity, currency: string): string {
  const name = {
    buy: 'Buy', sell: 'Sell', dividend: 'Dividends', interest: 'Interest', reward: 'Rewards', fee: 'Fee', deposit: 'Deposit',
    withdrawal: 'Withdrawal', split: 'Stock split', added: 'Already held', priced: 'First price', adjustment: 'Adjustment',
  }[e.kind]
  return e.symbol === currency && ['deposit', 'withdrawal', 'fee', 'adjustment'].includes(e.kind) ? name : `${name} · ${e.symbol}`
}

export const isIncome = ({ kind }: PortfolioActivity) => kind === 'dividend' || kind === 'interest' || kind === 'reward'

// The parts of investment income, in the order they are drawn.
export const INCOME = [
  { part: 'dividends', kind: 'dividend', label: 'Dividends', color: 'var(--color-chart)' },
  { part: 'interest', kind: 'interest', label: 'Interest', color: 'var(--color-income)' },
  { part: 'rewards', kind: 'reward', label: 'Rewards', color: 'var(--color-series-3)' },
] as const
