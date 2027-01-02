import { describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import type { ReportGroup, ReportSummary, ReportTrendBucket } from '../types/reports'
import {
  cashFlowSankey,
  cashFlowSideGroups,
  cashFlowStats,
  cashFlowTrend,
  reportGroupColor,
  savingsRate,
} from './reportsCashFlow'

const group = (key: string, name: string, income: string, spending: string, color?: string, count = 1): ReportGroup => ({
  key, id: null, name, ...(color ? { color } : {}), income, spending,
  income_complete: true, spending_complete: true, count,
})

const summary = (overrides: Partial<ReportSummary>): ReportSummary => ({ ...fx.reportSummary, ...overrides })

const bucket = (from: string, to: string, income: string, spending: string): ReportTrendBucket => ({
  from, to, income, spending, net: String(Number(income) - Number(spending)),
  income_complete: true, spending_complete: true, parts: [],
})

describe('Cash Flow totals and Savings rate', () => {
  it('shows Savings rate only for complete, unfiltered Personal totals with positive income', () => {
    const december = summary({
      income: '8600', spending: '5320', net: '3280',
      groups: [
        group('category:1', 'Salary', '6800', '0', '#20b59b'),
        group('category:2', 'Freelance', '1500', '0'),
        group('category:3', 'Dividends', '300', '0'),
        group('category:4', 'Housing', '0', '2600'),
      ],
    })
    expect(cashFlowStats(december, true, false)).toMatchObject({
      incomeLabel: 'Income', spendingLabel: 'Spending', netLabel: 'Net', savingsRate: '38.1%',
    })
    const overspend = summary({ income: '7788', spending: '9266', net: '-1478' })
    expect(savingsRate(overspend, true, false)).toBe('−19.0%')
    expect(savingsRate(december, false, false)).toBeNull()
    expect(savingsRate(december, true, true)).toBeNull()
    expect(savingsRate({ ...december, complete: false }, true, false)).toBeNull()
    expect(savingsRate({ ...december, missing: [{ currency: 'EUR', income: '0', spending: '68', count: 1 }] }, true, false)).toBeNull()
    expect(savingsRate({ ...december, income: '0', net: '-5320' }, true, false)).toBeNull()
    expect(savingsRate({ ...december, income: '-100' }, true, false)).toBeNull()
  })

  it('names the Personal and Household net and marks sides with missing rates', () => {
    const partial = summary({
      complete: false, income_complete: false, spending_complete: false,
      missing: [{ currency: 'EUR', income: '0', spending: '68', count: 1 }],
    })
    expect(cashFlowStats(partial, true, false)).toMatchObject({
      incomeLabel: 'Income', spendingLabel: 'Spending *', netLabel: 'Partial net', savingsRate: null,
    })
    expect(cashFlowStats({ ...partial, missing: undefined }, false, false)).toMatchObject({
      incomeLabel: 'Income', spendingLabel: 'Spending', netLabel: 'Shared net', savingsRate: null,
    })
    expect(cashFlowStats(partial, true, true).netLabel).toBe('Partial net')
    expect(cashFlowStats(summary({}), true, true)).toMatchObject({ netLabel: 'Filtered net', savingsRate: null })
  })
})

describe('Cash Flow Sankey', () => {
  it('puts Personal income on the left and spending plus Net left on the right', () => {
    const report = summary({
      income: '8600', spending: '5320', net: '3280',
      groups: [
        group('category:1', 'Salary', '6800', '0', '#20b59b'),
        group('category:2', 'Freelance', '1500', '0'),
        group('category:3', 'Dividends', '300', '0'),
        group('category:4', 'Housing', '0', '2600', '#6856e8'),
        group('category:5', 'Groceries', '0', '960', '#6c9cf3'),
        group('category:6', 'Dining', '0', '560', '#ffac5b'),
        group('category:7', 'Transport', '0', '480'),
        group('category:8', 'Shopping', '0', '420'),
        group('category:9', 'Utilities', '0', '300'),
      ],
    })
    const sankey = cashFlowSankey(report, fx.reportOptions)
    expect(sankey.empty).toBe(false)
    expect(sankey.left.map((node) => [node.name, node.amount])).toEqual([
      ['Salary', '6800'], ['Freelance', '1500'], ['Dividends', '300'],
    ])
    expect(sankey.right.map((node) => node.name)).toEqual([
      'Housing', 'Groceries', 'Dining', 'Transport', 'Shopping', 'Utilities', 'Net left',
    ])
    const net = sankey.right.at(-1)!
    expect(net).toMatchObject({ key: 'net-left', amount: '3280', value: 3280, color: 'var(--color-gain)' })
    expect(net.selection).toMatchObject({ name: 'Net left', amount: '3280', showPlus: true, kind: 'net', direction: 'net' })
    expect(sankey.right[1].selection).toMatchObject({ name: 'Groceries', kind: 'group', direction: 'spending', groupKey: 'category:5' })
    expect(sankey.left.reduce((sum, node) => sum + node.value, 0)).toBe(8600)
    expect(sankey.right.reduce((sum, node) => sum + node.value, 0)).toBe(8600)
    expect(sankey.total).toBe(8600)
  })

  const fixed = (amount: string) => ({ key: 'fixed_assets', name: 'Fixed assets', amount, complete: true })
  const debt = (amount: string) => ({ key: 'debt', name: 'Debt repayment', amount, complete: true })

  it('gives each other outflow its own branch and keeps the same total on both sides', () => {
    const groups = [group('category:1', 'Salary', '5000', '0'), group('category:2', 'Housing', '0', '2600')]
    const shape = (report: ReportSummary) => {
      const { left, right } = cashFlowSankey(report, null)
      expect(left.reduce((sum, n) => sum + n.value, 0)).toBe(right.reduce((sum, n) => sum + n.value, 0))
      return [left, right].map((side) => side.map((n) => [n.name, n.amount]))
    }
    expect(shape(summary({ income: '5000', spending: '2600', other_outflows: [fixed('700'), debt('50')], net: '1650', groups }))).toEqual([
      [['Salary', '5000']], [['Housing', '2600'], ['Fixed assets', '700'], ['Debt repayment', '50'], ['Net left', '1650']],
    ])
    expect(shape(summary({ income: '5000', spending: '2600', other_outflows: [fixed('9000')], net: '-6600', groups }))).toEqual([
      [['Salary', '5000'], ['Shortfall', '6600']], [['Housing', '2600'], ['Fixed assets', '9000']],
    ])
    expect(shape(summary({ income: '5000', spending: '2600', other_outflows: [fixed('0')], net: '2400', groups }))[1].map(([name]) => name)).toEqual(['Housing', 'Net left'])
    // Money back from a fixed asset sale or refund runs the other way and is
    // drawn on the left, but it is not income.
    expect(shape(summary({ income: '5000', spending: '2600', other_outflows: [fixed('-100')], net: '2500', groups }))).toEqual([
      [['Salary', '5000'], ['Fixed assets refunds', '100']], [['Housing', '2600'], ['Net left', '2500']],
    ])
    // Interest added to a loan keeps its label.
    expect(shape(summary({ income: '5000', spending: '2600', other_outflows: [debt('-100')], net: '2500', groups }))).toEqual([
      [['Salary', '5000'], ['Added to loans', '100']], [['Housing', '2600'], ['Net left', '2500']],
    ])
  })

  it('expands Fixed assets into its asset shares, merging nothing in the view and summing to the parent', () => {
    const home = { key: 'fixed_assets:asset:11', asset_id: 11, name: 'Home', amount: '30750', complete: true }
    const car = { key: 'fixed_assets:asset:12', asset_id: 12, name: 'Car', amount: '15000', complete: true }
    const other = { key: 'fixed_assets:other', name: 'Other fixed assets', amount: '750', complete: true }
    const groups = [group('category:1', 'Salary', '60000', '0'), group('category:2', 'Housing', '0', '7600')]
    const report = summary({
      income: '60000', spending: '7600', net: '5900', groups,
      other_outflows: [{ key: 'fixed_assets', name: 'Fixed assets', amount: '46500', complete: true, shares: [home, car, other] }],
    })
    const closed = cashFlowSankey(report, null)
    expect(closed.right).toHaveLength(3)
    const closedFixed = closed.right.find((node) => node.key === 'outflow:fixed_assets')!
    expect(closedFixed).toMatchObject({ name: 'Fixed assets', amount: '46500', value: 46500, toggleKey: 'outflow:fixed_assets', expanded: false })
    expect(closedFixed.children).toBeUndefined()
    expect(closed.right.reduce((sum, node) => sum + node.value, 0)).toBe(60000)

    const open = cashFlowSankey(report, null, undefined, new Set(['outflow:fixed_assets']))
    const parent = open.right.find((node) => node.key === 'outflow:fixed_assets')!
    expect(parent.expanded).toBe(true)
    expect(parent.value).toBe(46500)
    expect(parent.children?.map((node) => [node.key, node.name, node.amount, node.value])).toEqual([
      ['outflow:fixed_assets:asset:11', 'Home', '30750', 30750],
      ['outflow:fixed_assets:asset:12', 'Car', '15000', 15000],
      ['outflow:fixed_assets:other', 'Other fixed assets', '750', 750],
    ])
    expect(parent.children!.reduce((sum, node) => sum + node.value, 0)).toBe(parent.value)
    expect(parent.children![0].selection).toMatchObject({
      key: 'outflow:fixed_assets:asset:11', name: 'Home', amount: '30750', direction: 'principal',
      groupKey: 'fixed_assets:asset:11', parentKey: 'outflow:fixed_assets', parentSelectionKey: 'outflow:fixed_assets',
    })
    expect(parent.children![0].parentRowKey).toBe('outflow:fixed_assets')
    expect(open.left.reduce((sum, node) => sum + node.value, 0)).toBe(open.right.reduce((sum, node) => sum + node.value, 0))

    // Only Other fixed assets cannot be opened, as before.
    const onlyOther = summary({
      income: '60000', spending: '7600', net: '51650', groups,
      other_outflows: [{ key: 'fixed_assets', name: 'Fixed assets', amount: '750', complete: true, shares: [other] }],
    })
    const single = cashFlowSankey(onlyOther, null, undefined, new Set(['outflow:fixed_assets']))
      .right.find((node) => node.key === 'outflow:fixed_assets')!
    expect(single.toggleKey).toBeUndefined()
    expect(single.children).toBeUndefined()
    expect(single.value).toBe(750)
  })

  it('draws a refund share on the other side when a parent has shares running both ways', () => {
    const groups = [group('category:1', 'Salary', '5000', '0'), group('category:2', 'Housing', '0', '2600')]
    const report = summary({
      income: '5000', spending: '2600', net: '-22600', groups,
      other_outflows: [{
        key: 'fixed_assets', name: 'Fixed assets', amount: '25000', complete: true,
        shares: [
          { key: 'fixed_assets:asset:11', asset_id: 11, name: 'Home', amount: '30000', complete: true },
          { key: 'fixed_assets:asset:12', asset_id: 12, name: 'Car', amount: '-5000', complete: true },
        ],
      }],
    })
    const sankey = cashFlowSankey(report, null, undefined, new Set(['outflow:fixed_assets']))
    const parent = sankey.right.find((node) => node.key === 'outflow:fixed_assets')!
    expect(parent.value).toBe(30000)
    expect(parent.children?.map((node) => [node.name, node.amount])).toEqual([['Home', '30000']])
    const refund = sankey.left.find((node) => node.key === 'outflow:fixed_assets:asset:12')!
    expect(refund).toMatchObject({ name: 'Car refunds', amount: '5000', value: 5000 })
    expect(refund.selection).toMatchObject({ name: 'Car', amount: '-5000', direction: 'principal', groupKey: 'fixed_assets:asset:12' })
    expect(sankey.left.reduce((sum, node) => sum + node.value, 0)).toBe(sankey.right.reduce((sum, node) => sum + node.value, 0))
  })

  it('counts other outflows as saved in Savings rate', () => {
    expect(savingsRate(summary({ income: '5000', spending: '2600', other_outflows: [fixed('750')], net: '1650' }), true, false)).toBe('48.0%')
  })

  it('stacks other outflows on spending in the trend', () => {
    const paid = { ...bucket('2026-01-01', '2026-02-01', '5000', '2600'), other_outflows: [fixed('700'), debt('50')], net: '1650' }
    const parts = (trend: ReportTrendBucket[]) => cashFlowTrend(summary({ every: 'month', trend })).buckets[0].parts.map((p) => [p.name, p.plot, p.offset])
    expect(parts([paid])).toEqual([['Income', 5000, 0], ['Spending', 2600, 0], ['Fixed assets', 700, 2600], ['Debt repayment', 50, 3300]])
    const plain = Array.from({ length: 16 }, () => bucket('2026-02-01', '2026-03-01', '0', '0'))
    expect(parts([paid, ...plain])).toEqual([['Income', 5000, 0], ['Spending', -2600, 0], ['Fixed assets', -700, -2600], ['Debt repayment', -50, -3300]])
    const view = cashFlowTrend(summary({ every: 'month', trend: [paid, ...plain] }))
    expect(view.out).toEqual(['Spending', 'fixed assets', 'debt repayment'])
    expect(view.buckets[0].parts[2].selection).toMatchObject({ direction: 'principal', groupKey: 'fixed_assets', from: '2026-01-01', to: '2026-02-01' })
    expect(cashFlowTrend(summary({ trend: plain })).out).toEqual(['Spending'])
  })

  it('puts Shortfall on the left for an overspent month and never adds it to income', () => {
    const report = summary({
      income: '7788', spending: '9266', net: '-1478',
      groups: [
        group('category:1', 'Salary', '7788', '0'),
        group('category:2', 'Travel', '0', '9000'),
        group('category:3', 'Dining', '0', '266'),
      ],
    })
    const sankey = cashFlowSankey(report, null)
    expect(sankey.left.map((node) => [node.name, node.amount, node.value])).toEqual([
      ['Salary', '7788', 7788],
      ['Shortfall', '1478', 1478],
    ])
    const shortfall = sankey.left[1]
    expect(shortfall.color).toBe('var(--color-loss)')
    expect(shortfall.selection).toMatchObject({ name: 'Shortfall', amount: '-1478', showPlus: true, direction: 'net' })
    expect(sankey.right.map((node) => node.name)).toEqual(['Travel', 'Dining'])
    expect(sankey.right.some((node) => node.key === 'net-left')).toBe(false)
    expect(sankey.left.find((node) => node.name === 'Salary')!.amount).toBe('7788')
    expect(sankey.left.reduce((sum, node) => sum + node.value, 0)).toBe(9266)
    expect(sankey.right.reduce((sum, node) => sum + node.value, 0)).toBe(9266)
  })

  it('keeps a net refund group on the left and out of spending categories', () => {
    const report = summary({
      income: '5000', spending: '4404', net: '596',
      groups: [
        group('category:1', 'Salary', '5000', '0'),
        group('category:2', 'Groceries', '0', '4774', '#6c9cf3'),
        group('category:3', 'Shopping', '0', '-370', '#df79a1'),
      ],
    })
    const sankey = cashFlowSankey(report, null)
    expect(sankey.left.map((node) => [node.name, node.amount])).toEqual([
      ['Salary', '5000'], ['Shopping refunds', '370'],
    ])
    // The node label keeps its positive width amount, but the selection
    // carries the signed spending value so the selection bar, the detail
    // footer and the summed rows all show -370.
    expect(sankey.left[1].selection).toMatchObject({
      name: 'Shopping refunds', amount: '-370', kind: 'refund', direction: 'spending', groupKey: 'category:3',
    })
    expect(sankey.right.map((node) => [node.name, node.amount])).toEqual([
      ['Groceries', '4774'], ['Net left', '596'],
    ])
    expect(sankey.left.reduce((sum, node) => sum + node.value, 0)).toBe(5370)
    expect(sankey.right.reduce((sum, node) => sum + node.value, 0)).toBe(5370)
    expect(cashFlowSankey(summary({ income: '0', spending: '0', net: '0', groups: [] }), null).empty).toBe(true)
  })
})

describe('Cash Flow Trend buckets', () => {
  const months = Array.from({ length: 12 }, (_, i) => {
    const m = String(i + 1).padStart(2, '0')
    const next = i === 11 ? '2026-12-28' : `2026-${String(i + 2).padStart(2, '0')}-01`
    return bucket(`2026-${m}-01`, next, '1000', '500')
  })

  it('keeps a year of months side by side with month names under the bars', () => {
    const trend = cashFlowTrend(summary({ from: '2026-01-01', to: '2026-12-28', every: 'month', trend: months }))
    expect(trend.dense).toBe(false)
    expect(trend.buckets).toHaveLength(12)
    expect(trend.buckets.map((b) => b.tick)).toEqual(['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'])
    expect(trend.buckets[0].label).toBe('January 2026')
    expect(trend.buckets[0].parts.map((p) => [p.name, p.plot, p.offset])).toEqual([
      ['Income', 1000, 0], ['Spending', 500, 0],
    ])
    expect(trend.buckets[0].selection).toMatchObject({
      name: 'January 2026', amount: '500', showPlus: true, kind: 'bucket',
      direction: 'net', from: '2026-01-01', to: '2026-02-01',
    })
    expect(trend.buckets[0].parts[1].selection).toMatchObject({
      name: 'Spending · January 2026', amount: '500', series: 'Spending',
      direction: 'spending', from: '2026-01-01', to: '2026-02-01',
    })
    expect(trend.buckets[11].label).toBe('Dec 1 – Dec 27, 2026')
    const long = cashFlowTrend(summary({
      from: '2024-01-01', to: '2026-12-28', every: 'month', trend: [bucket('2024-01-01', '2024-02-01', '1000', '500')],
    }))
    expect(long.buckets[0]).toMatchObject({ tick: 'Jan ’24', label: 'January 2024' })
  })

  it('moves spending below zero when there are more than sixteen buckets and follows partial flags', () => {
    const days = Array.from({ length: 20 }, (_, i) => {
      const d = String(i + 1).padStart(2, '0')
      const next = String(i + 2).padStart(2, '0')
      return bucket(`2026-03-${d}`, `2026-03-${next}`, '100', i === 1 ? '-30' : '40')
    })
    const trend = cashFlowTrend(summary({ from: '2026-03-01', to: '2026-03-21', every: 'day', trend: days }))
    expect(trend.dense).toBe(true)
    expect(trend.buckets[0].parts.map((p) => [p.name, p.plot])).toEqual([['Income', 100], ['Spending', -40]])
    expect(trend.buckets[1].parts[1].plot).toBe(30)
    const partial = cashFlowTrend(summary({
      every: 'total', trend: [{ ...bucket('2026-01-01', '2026-12-28', '100', '50'), spending_complete: false }],
    }))
    expect(partial.buckets[0]).toMatchObject({ tick: 'Total', label: 'Jan 1 – Dec 27, 2026', partial: true })
    expect(partial.partial).toBe(false)
    expect(cashFlowTrend(summary({ complete: false, missing: undefined, trend: months })).partial).toBe(true)
  })
})

describe('Cash Flow group colours and side lists', () => {
  it('keeps category colours and gives stable colours to merchants and accounts', () => {
    const groceries = group('category:1', 'Groceries', '0', '100', '#6c9cf3')
    expect(reportGroupColor(groceries, 'category', fx.reportOptions)).toBe('#6c9cf3')
    const merchant = group('merchant:Green Market', 'Green Market', '0', '100')
    expect(reportGroupColor(merchant, 'merchant', fx.reportOptions)).toBe(reportGroupColor(merchant, 'merchant', fx.reportOptions))
    const account = group('account:1', 'Checking', '0', '100')
    expect(reportGroupColor(account, 'account', fx.reportOptions)).toMatch(/^var\(--color-series-/)
    expect(reportGroupColor(group('account:2', 'Savings', '0', '100'), 'account', fx.reportOptions)).not.toBe(reportGroupColor(account, 'account', fx.reportOptions))
  })

  it('lists groups by signed amount with a net refund last on the spending side', () => {
    const report = summary({
      groups: [
        group('category:1', 'Groceries', '0', '100', '#6c9cf3'),
        group('category:2', 'Shopping', '0', '-370', '#df79a1'),
        group('category:3', 'Salary', '5000', '0'),
      ],
    })
    const spending = cashFlowSideGroups(report, 'spending', null)
    expect(spending.map((row) => [row.name, row.amount, row.negative])).toEqual([
      ['Groceries', '100', false], ['Shopping', '-370', true],
    ])
    expect(cashFlowSideGroups(report, 'income', null).map((row) => row.name)).toEqual(['Salary'])
  })

  it('never labels direction groups or refunds with the mixed-direction group count', () => {
    const report = summary({
      count: 42,
      groups: [
        group('account:7', 'Checking', '8000', '-200', undefined, 42),
        group('merchant:Green Market', 'Green Market', '100', '300', undefined, 7),
        group('category:1', 'Groceries', '0', '400', '#6c9cf3', 40),
      ],
    })
    for (const side of ['income', 'spending'] as const) {
      for (const row of cashFlowSideGroups(report, side, null)) {
        expect(row.selection.count).toBeUndefined()
        expect('count' in row).toBe(false)
      }
    }
    const sankey = cashFlowSankey(report, null)
    for (const node of [...sankey.left, ...sankey.right]) {
      if (node.selection.kind === 'net') expect(node.selection.count).toBe(42)
      else expect(node.selection.count).toBeUndefined()
    }
  })
})
