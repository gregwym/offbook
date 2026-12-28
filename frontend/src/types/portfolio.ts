import type { Interval } from '../lib/period'
import type { Vesting } from '../lib/vesting'
import type { NetWorthPoint } from './dashboard'

// Portfolio mirrors backend service.Portfolio. Money is in `currency`, as
// decimal strings. start + net_deposits.total + gain.total = end.
export type Portfolio = {
  currency: string
  // The first and the last day, both included. `from` is later than asked when
  // the records of an account start later (limited_by).
  from: string
  to: string
  interval: Interval
  limited_by: number[]
  // The report ends with what is held now.
  current: boolean
  accounts: PortfolioAccount[]
  // The first point is the close before `from`. There are none when the
  // accounts have no day in common.
  points: PortfolioPoint[]
  start: string
  end: string
  net_deposits: { total: string; deposits: string; withdrawals: string; other: string }
  gain: PortfolioGain
  // Time-weighted, as a fraction. Null when it cannot be told.
  return: string | null
  holdings: PortfolioHolding[]
  income: PortfolioIncome[]
  complete: boolean
  // What has no price until priced_from, or none at all.
  unpriced: { asset_id: number; symbol: string; kind: string; priced_from: string | null }[]
  oldest_price: string | null
  // The latest few of activity_count.
  activity: PortfolioActivity[]
  activity_count: number
  // The value of all accounts a household shares, when some share only their
  // balance. Everything else covers the others.
  shared: { value: string; complete: boolean; points: NetWorthPoint[] } | null
}

export type PortfolioAccount = {
  account_id: number
  name: string
  account_type: string
  owner_user_id: number
  visibility: 'balance_only' | 'balance_and_txns'
  selected: boolean
  // What it holds now.
  value: string
  complete: boolean
  records_from: string | null
  // It held something before its records start.
  starts_with_balance: boolean
  start: string
  end: string
}

// Everything but the value counts from the start of the period.
export type PortfolioPoint = { date: string; value: string; net_deposits: string; gain: string; return: string | null; complete: boolean }

export type PortfolioGain = { total: string; market: string; dividends: string; interest: string; rewards: string; fees: string }

// One asset across the accounts. One that was sold in the period has no
// quantity left, but a gain. The vesting fields split quantity; value counts
// only the vested units.
export type PortfolioHolding = Vesting & {
  asset_id: number
  symbol: string
  name: string
  kind: string
  quantity: string
  price: string | null
  price_as_of: string | null
  value: string | null
  unconfirmed: boolean
  accounts: { account_id: number; quantity: string; vested_quantity?: string; value: string | null; cost: string | null }[]
  start: string
  net_invested: string
  gain: PortfolioGain
  trend: { date: string; price: string }[]
  // Null when it is not known for every unit, for money, and in the past.
  cost: string | null
}

// The days [from, to).
export type PortfolioIncome = { from: string; to: string; dividends: string; interest: string; rewards: string }

export type PortfolioActivityKind =
  | 'buy' | 'sell' | 'dividend' | 'interest' | 'reward' | 'fee' | 'deposit' | 'withdrawal'
  // Its units change and its value does not.
  | 'split'
  // Its history, or its first price, starts here. It was there before.
  | 'added' | 'priced'
  | 'adjustment'

export type PortfolioActivity = {
  // The entry to open, if one says it.
  transaction_id: number | null
  date: string
  kind: PortfolioActivityKind
  account_id: number
  asset_id: number
  symbol: string
  quantity: string
  // With the sign of the money: negative for a purchase. Null without a price.
  value: string | null
  // True when value is a market valuation, not a recorded payment (an unpaired buy).
  value_estimated?: boolean
  label: string
  counter_symbol?: string
  counter_quantity?: string
  net_deposit: string
}
