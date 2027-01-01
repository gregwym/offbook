import { describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import type { ReportGroup, ReportSummary, ReportTrendBucket } from '../types/reports'
import {
  areaFallback,
  breakdownGroups,
  breakdownTrend,
  donutModel,
  treemapLayout,
} from './reportsBreakdown'

const group = (key: string, name: string, income: string, spending: string, color?: string, count = 1): ReportGroup => ({
  key, name, ...(color ? { color } : {}), income, spending,
  income_complete: true, spending_complete: true, count,
})

const summary = (overrides: Partial<ReportSummary> = {}): ReportSummary => ({
  ...fx.reportSummary,
  ...overrides,
})

const month = (from: string, to: string, parts: ReportTrendBucket['parts'], spending: string): ReportTrendBucket => ({
  from, to, income: '0', spending, net: String(-Number(spending)),
  income_complete: true, spending_complete: true, parts,
})

describe('Spending and Income groups', () => {
  it('shows the September net-refund sample with positive-group shares and a separate refund row', () => {
    const report = summary({
      income: '8000', spending: '4404', net: '3596', count: 9,
      groups: [
        group('category:1', 'Salary', '8000', '0', '#20b59b', 2),
        group('category:2', 'Groceries', '0', '4774', '#6c9cf3', 6),
        group('category:3', 'Shopping', '0', '-370', '#df79a1', 2),
      ],
    })
    const spending = breakdownGroups(report, 'spending', fx.reportOptions)
    expect(spending.rows.map((row) => row.name)).toEqual(['Groceries', 'Shopping'])
    expect(spending.rows[0]).toMatchObject({ amount: '4774', share: '100%', negative: false, color: '#6c9cf3' })
    expect(spending.rows[1]).toMatchObject({ amount: '-370', share: null, negative: true, color: '#df79a1' })
    expect(spending.rows[1].selection).toMatchObject({
      name: 'Shopping', amount: '-370', kind: 'group', count: 2, direction: 'spending', groupKey: 'category:3',
    })
    expect(spending).toMatchObject({
      total: '4404', positiveTotal: '4774', negativeTotal: '-370', hasNegative: true, sharesAllowed: true,
    })
    expect(spending.whole).toMatchObject({ name: 'Spending', amount: '4404', kind: 'whole', direction: 'spending' })

    const donut = donutModel(spending, 'Spending')
    expect(donut.centerLabel).toBe('Positive groups')
    expect(donut.centerAmount).toBe('4774')
    expect(donut.slices.map((slice) => [slice.row.name, slice.fraction, slice.offset])).toEqual([['Groceries', 1, 0]])

    const income = breakdownGroups(report, 'income', fx.reportOptions)
    expect(income.rows.map((row) => [row.name, row.amount, row.share])).toEqual([['Salary', '8000', '100%']])
    expect(donutModel(income, 'Income')).toMatchObject({ centerLabel: 'Income', centerAmount: '8000' })
  })

  it('keeps the server category color fixed even when options or ordering differ', () => {
    const report = summary({
      spending: '3000',
      groups: [
        group('category:1', 'Groceries', '0', '2000', '#abcdef'),
        group('category:2', 'Dining', '0', '1000', '#123456'),
      ],
    })
    const rows = breakdownGroups(report, 'spending', fx.reportOptions).rows
    expect(rows.map((row) => [row.name, row.color, row.share])).toEqual([
      ['Groceries', '#abcdef', '67%'],
      ['Dining', '#123456', '33%'],
    ])
    expect(breakdownGroups(report, 'income', fx.reportOptions).rows).toEqual([])
  })

  it('hides shares only on the side with a missing rate and falls back to signed Rank for area charts', () => {
    const report = summary({
      complete: false, spending_complete: false,
      income: '8000', spending: '1000', net: '7000',
      groups: [
        group('category:1', 'Salary', '8000', '0', '#20b59b'),
        group('category:2', 'Groceries', '0', '700', '#6c9cf3'),
        group('category:3', 'Dining', '0', '300', '#ffac5b'),
      ],
      missing: [{ currency: 'EUR', income: '0', spending: '68', count: 1 }],
    })
    const spending = breakdownGroups(report, 'spending', fx.reportOptions)
    expect(spending.sharesAllowed).toBe(false)
    expect(spending.partial).toBe(true)
    expect(spending.rows.every((row) => row.share == null)).toBe(true)
    expect(areaFallback(report, 'spending', 'donut')).toBe('missing')
    expect(areaFallback(report, 'spending', 'treemap')).toBe('missing')
    expect(areaFallback(report, 'spending', 'rank')).toBeNull()
    expect(areaFallback(report, 'spending', 'trend')).toBeNull()

    // A missing spending rate does not remove the Income tab's shares.
    const income = breakdownGroups(report, 'income', fx.reportOptions)
    expect(income.sharesAllowed).toBe(true)
    expect(income.rows[0].share).toBe('100%')
    expect(areaFallback(report, 'income', 'donut')).toBeNull()

    const householdPartial = summary({
      complete: false, spending_complete: false, count: undefined, missing: undefined,
    })
    expect(areaFallback(householdPartial, 'spending', 'donut')).toBe('missing')
  })

  it('uses a signed Rank when net spending is zero or negative', () => {
    const report = summary({
      income: '0', spending: '-370', net: '370', count: 2,
      groups: [group('category:3', 'Shopping', '0', '-370', '#df79a1', 2)],
    })
    const groups = breakdownGroups(report, 'spending', fx.reportOptions)
    expect(groups.rows).toHaveLength(1)
    expect(groups.rows[0]).toMatchObject({ name: 'Shopping', amount: '-370', share: null, negative: true })
    expect(groups.totalValue).toBe(-370)
    expect(areaFallback(report, 'spending', 'donut')).toBe('nonpositive')
    expect(areaFallback(report, 'spending', 'treemap')).toBe('nonpositive')
    expect(areaFallback(report, 'spending', 'rank')).toBeNull()
    expect(areaFallback(report, 'spending', 'trend')).toBeNull()
    expect(donutModel(groups, 'Spending').slices).toEqual([])
  })
})

describe('Spending and Income trends', () => {
  const report = summary({
    from: '2026-01-01', to: '2026-03-01', every: 'month',
    spending: '1800',
    groups: [
      group('category:1', 'Groceries', '0', '1500', '#6c9cf3'),
      group('category:2', 'Dining', '0', '500', '#ffac5b'),
      group('category:3', 'Shopping', '0', '-200', '#df79a1'),
    ],
    trend: [
      month('2026-01-01', '2026-02-01', [
        { key: 'category:1', income: '0', spending: '1000', income_complete: true, spending_complete: true },
        { key: 'category:2', income: '0', spending: '300', income_complete: true, spending_complete: true },
        { key: 'category:3', income: '0', spending: '-500', income_complete: true, spending_complete: true },
      ], '800'),
      month('2026-02-01', '2026-03-01', [
        { key: 'category:3', income: '0', spending: '300', income_complete: true, spending_complete: true },
        { key: 'category:1', income: '0', spending: '500', income_complete: true, spending_complete: true },
        { key: 'category:2', income: '0', spending: '200', income_complete: true, spending_complete: true },
      ], '1000'),
    ],
  })

  it('stacks positives up and refunds down in ranking order', () => {
    const trend = breakdownTrend(report, 'spending', fx.reportOptions, 'stacked', true)
    expect(trend).toMatchObject({ layout: 'stacked', stacked: true, compact: false, partial: false })
    expect(trend.groups.map((row) => row.name)).toEqual(['Groceries', 'Dining', 'Shopping'])
    expect(trend.buckets.map((bucket) => [bucket.label, bucket.tick, bucket.amount])).toEqual([
      ['January 2026', 'Jan', '800'],
      ['February 2026', 'Feb', '1000'],
    ])
    expect(trend.buckets[0].parts.map((part) => [part.name, part.plot, part.offset, part.amount])).toEqual([
      ['Groceries', 1000, 0, '1000'],
      ['Dining', 300, 1000, '300'],
      ['Shopping', -500, 0, '-500'],
    ])
    expect(trend.buckets[1].parts.map((part) => [part.name, part.plot, part.offset])).toEqual([
      ['Groceries', 500, 0],
      ['Dining', 200, 500],
      ['Shopping', 300, 700],
    ])
    expect(trend.buckets[0].parts[0].selection).toMatchObject({
      name: 'Groceries · January 2026', amount: '1000', kind: 'part', groupKey: 'category:1',
      direction: 'spending', from: '2026-01-01', to: '2026-02-01',
    })
    expect(trend.buckets[0].selection).toMatchObject({
      name: 'January 2026', amount: '800', kind: 'bucket', direction: 'spending', from: '2026-01-01', to: '2026-02-01',
    })
  })

  it('keeps a trend group whose purchases and refunds cancel across periods', () => {
    const cancelled = summary({
      from: '2026-01-01', to: '2026-03-01', every: 'month', spending: '1800',
      groups: [
        group('category:1', 'Groceries', '0', '1800', '#6c9cf3'),
        group('category:2', 'Shopping', '0', '0', '#df79a1'),
      ],
      trend: [
        month('2026-01-01', '2026-02-01', [
          { key: 'category:1', income: '0', spending: '1000', income_complete: true, spending_complete: true },
          { key: 'category:2', income: '0', spending: '300', income_complete: true, spending_complete: true },
        ], '1300'),
        month('2026-02-01', '2026-03-01', [
          { key: 'category:1', income: '0', spending: '800', income_complete: true, spending_complete: true },
          { key: 'category:2', income: '0', spending: '-300', income_complete: true, spending_complete: true },
        ], '500'),
      ],
    })
    const ranking = breakdownGroups(cancelled, 'spending', fx.reportOptions)
    expect(ranking.rows.map((row) => row.name)).toEqual(['Groceries'])

    const trend = breakdownTrend(cancelled, 'spending', fx.reportOptions, 'stacked', true)
    expect(trend.groups.map((row) => [row.name, row.amount, row.color])).toEqual([
      ['Groceries', '1800', '#6c9cf3'],
      ['Shopping', '0', '#df79a1'],
    ])
    expect(trend.buckets.map((bucket) => bucket.parts.map((part) => [part.name, part.plot, part.offset]))).toEqual([
      [['Groceries', 1000, 0], ['Shopping', 300, 1000]],
      [['Groceries', 800, 0], ['Shopping', -300, 0]],
    ])
    expect(trend.buckets.map((bucket) => bucket.parts.reduce((sum, part) => sum + part.plot, 0)))
      .toEqual([1300, 500])
  })

  it('puts Grouped bars at zero when they fit and stacks with a dense notice when they do not', () => {
    const grouped = breakdownTrend(report, 'spending', fx.reportOptions, 'grouped', true)
    expect(grouped).toMatchObject({ layout: 'grouped', stacked: false, compact: false })
    expect(grouped.buckets.every((bucket) => bucket.parts.every((part) => part.offset === 0))).toBe(true)

    const categories = Array.from({ length: 4 }, (_, index) =>
      group(`category:${index + 1}`, `Category ${index + 1}`, '0', String(100 - index * 10), undefined, 1))
    const buckets: ReportTrendBucket[] = Array.from({ length: 20 }, (_, index) => {
      const from = `2026-03-${String(index + 1).padStart(2, '0')}`
      const to = `2026-03-${String(index + 2).padStart(2, '0')}`
      return {
        from, to, income: '0', spending: '340', net: '-340',
        income_complete: true, spending_complete: true,
        parts: categories.map((item) => ({
          key: item.key, income: '0', spending: '85', income_complete: true, spending_complete: true,
        })),
      }
    })
    const dense = summary({
      from: '2026-03-01', to: '2026-03-21', every: 'day',
      spending: '6800', groups: categories, trend: buckets,
    })
    const narrow = breakdownTrend(dense, 'spending', fx.reportOptions, 'grouped', false)
    expect(narrow).toMatchObject({ layout: 'grouped', stacked: true, compact: true })
    expect(narrow.buckets[0].parts.map((part) => part.offset)).toEqual([0, 85, 170, 255])
    const wide = breakdownTrend(dense, 'spending', fx.reportOptions, 'grouped', true)
    expect(wide).toMatchObject({ layout: 'grouped', stacked: false, compact: false })
    expect(wide.buckets[0].parts.map((part) => part.offset)).toEqual([0, 0, 0, 0])
  })
})

describe('Treemap layout', () => {
  it('fills the box with positive groups only and leaves net refunds to the ranking', () => {
    const report = summary({
      spending: '6700',
      groups: [
        group('category:1', 'Groceries', '0', '5000', '#6c9cf3'),
        group('category:2', 'Dining', '0', '3000', '#ffac5b'),
        group('category:3', 'Shopping', '0', '-370', '#df79a1'),
        group('category:none', 'Uncategorized', '0', '2000', '#8395ac'),
      ],
    })
    const rows = breakdownGroups(report, 'spending', fx.reportOptions).rows
    const wide = treemapLayout(rows, false)
    expect(wide.map((tile) => tile.row.name)).toEqual(['Groceries', 'Dining', 'Uncategorized'])
    const area = wide.reduce((sum, tile) => sum + tile.w * tile.h, 0)
    expect(area).toBeCloseTo(10000, 5)
    for (const tile of wide) {
      expect(tile.x).toBeGreaterThanOrEqual(0)
      expect(tile.y).toBeGreaterThanOrEqual(0)
      expect(tile.x + tile.w).toBeLessThanOrEqual(100.000001)
      expect(tile.y + tile.h).toBeLessThanOrEqual(100.000001)
    }
    // Equal halves split into columns on a wide surface and rows on a narrow one.
    const pair = rows.filter((row) => row.name === 'Groceries' || row.name === 'Dining')
    const pairWide = treemapLayout(pair, false).sort((a, b) => a.x - b.x)
    expect(pairWide[0].w).toBeCloseTo(62.5, 5)
    expect(pairWide[0].h).toBe(100)
    const pairNarrow = treemapLayout(pair, true).sort((a, b) => a.y - b.y)
    expect(pairNarrow[0].w).toBe(100)
    expect(pairNarrow[0].h).toBeCloseTo(62.5, 5)
  })
})
