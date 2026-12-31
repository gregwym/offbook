import { describe, expect, it } from 'vitest'
import { showsTotalCost } from './totalCost'
import type { Account } from '../types/account'
import type { Category } from '../types/category'
import type { Transaction } from '../types/transaction'

const account = { id: 10, primary_quote_asset_id: 1 } as Account
const base = { id: 1, kind: 'flow', amount: '5', asset_id: 2, account_id: 10, transfer_pair_id: null } as Transaction
const categories = new Map<number, Category>([
  [1, { id: 1, name: 'Income', slug: 'income', is_system: true } as Category],
  [2, { id: 2, name: 'Rewards', slug: 'rewards', parent_id: 1, is_system: true } as Category],
  [3, { id: 3, name: 'Transfer', slug: 'transfer', is_system: true } as Category],
  [4, { id: 4, name: 'Buys', slug: 'investment-buys', is_system: true } as Category],
  [5, { id: 5, name: 'Splits', slug: 'stock-splits', is_system: true } as Category],
])

describe('showsTotalCost (#1261)', () => {
  it('offers the field for unpriced single-sided inflows, once filled too', () => {
    expect(showsTotalCost({ ...base, category_id: 3 }, account, categories)).toBe(true)
    expect(showsTotalCost({ ...base, category_id: null }, account, categories)).toBe(true)
    expect(showsTotalCost({ ...base, kind: 'opening_balance', category_id: null }, account, categories)).toBe(true)
    expect(showsTotalCost({ ...base, category_id: 1, total_cost: '40' }, account, categories)).toBe(true)
  })

  it('offers it for a priced inflow whose close is missing, never for cash', () => {
    expect(showsTotalCost({ ...base, category_id: 2, total_cost_fillable: true }, account, categories)).toBe(true)
    expect(showsTotalCost({ ...base, category_id: 4, total_cost_fillable: true }, account, categories)).toBe(true)
    expect(showsTotalCost({ ...base, asset_id: 1, category_id: 2, total_cost_fillable: true }, account, categories)).toBe(false)
  })

  it('hides it for priced inflows, cash, outflows and trades', () => {
    expect(showsTotalCost({ ...base, category_id: 2 }, account, categories)).toBe(false)
    expect(showsTotalCost({ ...base, category_id: 4 }, account, categories)).toBe(false)
    expect(showsTotalCost({ ...base, category_id: 5 }, account, categories)).toBe(false)
    expect(showsTotalCost({ ...base, asset_id: 1, category_id: 3 }, account, categories)).toBe(false)
    expect(showsTotalCost({ ...base, amount: '-5', category_id: 3 }, account, categories)).toBe(false)
    expect(showsTotalCost({ ...base, kind: 'trade_leg', category_id: 3 }, account, categories)).toBe(false)
    expect(showsTotalCost({ ...base, transfer_pair_id: 99, category_id: 3 }, account, categories)).toBe(false)
  })
})
