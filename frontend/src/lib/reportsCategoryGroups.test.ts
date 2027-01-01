import { describe, expect, it } from 'vitest'
import type { ReportGroup, ReportSummary, ReportTrendBucket } from '../types/reports'
import { categoryCatalog } from './categoryTree'
import { groupReportCategories, reportGroupTarget, targetCategoryIDs } from './categoryGroups'
import { breakdownGroups, breakdownTrend, donutModel, treemapLayout } from './reportsBreakdown'
import { cashFlowSankey, cashFlowSideGroups } from './reportsCashFlow'
import { EMPTY_REPORT_FILTERS, detailRequestParams, intersectCategoryIDs } from './reports'
import * as fx from '../test/fixtures'

const cat = (id: number, name: string, parent_id: number | null = null, color: string | null = null) => ({ id, name, parent_id, color })
const catalog = categoryCatalog([
  cat(1, 'Food & Dining', null, '#3B82F6'),
  cat(2, 'Groceries', 1, '#10B981'),
  cat(3, 'Restaurants', 1, '#F59E0B'),
  cat(4, 'Shopping', null, '#EC4899'),
  cat(5, 'Utilities', null, '#8B5CF6'),
  cat(11, 'Coffee', 1, '#06B6D4'),
  cat(12, 'Coffee', 4, '#F97316'),
])

const group = (key: string, name: string, income: string, spending: string, color?: string, count = 1): ReportGroup => ({
  key, id: null, name, ...(color ? { color } : {}), income, spending,
  income_complete: true, spending_complete: true, count,
})

const bucket = (from: string, to: string, parts: ReportTrendBucket['parts'], spending: string): ReportTrendBucket => ({
  from, to, income: '0', spending, net: String(-Number(spending)),
  income_complete: true, spending_complete: true, parts,
})
const part = (key: string, spending: string) => ({ key, income: '0', spending, income_complete: true, spending_complete: true })

const summary = (overrides: Partial<ReportSummary> = {}): ReportSummary => ({
  ...fx.reportSummary,
  income: '3000', spending: '1000', net: '2000', count: 8,
  groups: [
    group('category:1', 'Food & Dining', '0', '30', '#3B82F6'),
    group('category:2', 'Groceries', '0', '380', '#10B981'),
    group('category:3', 'Restaurants', '0', '210', '#F59E0B'),
    group('category:4', 'Shopping', '0', '250', '#EC4899'),
    group('category:5', 'Utilities', '0', '130', '#8B5CF6'),
  ],
  ...overrides,
})

describe('groupReportCategories', () => {
  it('sums direct and child rows by parent and finds a parent named only by the catalog', () => {
    const groups = groupReportCategories(summary(), catalog, 'spending')
    expect(groups.map((g) => [g.key, g.name, g.income, g.spending, g.children.map((c) => c.key)])).toEqual([
      ['category:1', 'Food & Dining', '0', '620', ['category:2', 'category:3']],
      ['category:4', 'Shopping', '0', '250', []],
      ['category:5', 'Utilities', '0', '130', []],
    ])
    expect(reportGroupTarget(groups[0])).toEqual({ categoryID: 1, subcategoryIDs: [2, 3] })
    expect(targetCategoryIDs(reportGroupTarget(groups[0]))).toEqual([1, 2, 3])

    const noDirect = groupReportCategories(summary({
      groups: [group('category:2', 'Groceries', '0', '380'), group('category:3', 'Restaurants', '0', '210')],
    }), catalog, 'spending')
    expect(noDirect).toHaveLength(1)
    expect(noDirect[0]).toMatchObject({ key: 'category:1', name: 'Food & Dining', spending: '590', direct: null })
    expect(noDirect[0].children.map((c) => c.key)).toEqual(['category:2', 'category:3'])
  })

  it('keeps same-name children in separate groups and unknown categories on their own', () => {
    const groups = groupReportCategories(summary({
      groups: [group('category:11', 'Coffee', '0', '40'), group('category:12', 'Coffee', '0', '90'), group('category:99', 'Mystery', '0', '20')],
    }), catalog, 'spending')
    expect(groups.map((g) => [g.name, g.spending, g.children.map((c) => c.key)])).toEqual([
      ['Food & Dining', '40', ['category:11']],
      ['Shopping', '90', ['category:12']],
      ['Mystery', '20', []],
    ])
  })
})

describe('income categories', () => {
  const incomeCatalog = categoryCatalog([cat(20, 'Income'), cat(21, 'Salary', 20), cat(22, 'Rewards', 20), cat(2, 'Food & Dining')])
  const report = summary({
    income: '900', spending: '300', net: '600',
    groups: [
      group('category:21', 'Salary', '1000', '0'),
      group('category:22', 'Rewards', '-100', '0'),
      group('category:2', 'Food & Dining', '0', '300'),
    ],
  })

  it('lists them without the one Income parent, and a negative one lowers the total', () => {
    const groups = breakdownGroups(report, 'income', fx.reportOptions, incomeCatalog)
    expect(groups.listRows.map((r) => [r.name, r.amount, r.negative, r.expandable])).toEqual([
      ['Salary', '1000', false, false], ['Rewards', '-100', true, false],
    ])
    expect(groups.total).toBe('900')
  })

  it('draws a negative one on the other side so both sides of the flow are equal', () => {
    const flow = cashFlowSankey(report, fx.reportOptions, incomeCatalog)
    expect(flow.left.map((n) => [n.name, n.value])).toEqual([['Salary', 1000]])
    expect(flow.right.map((n) => [n.name, n.value])).toEqual([['Food & Dining', 300], ['Rewards (negative)', 100], ['Net left', 600]])
    expect(flow.right[1].selection).toMatchObject({ amount: '-100', direction: 'income', groupKey: 'category:22' })
  })
})

describe('grouped Spending/Income breakdown', () => {
  it('shows one row per parent by subtotal with shares and no children until expanded', () => {
    const groups = breakdownGroups(summary(), 'spending', fx.reportOptions, catalog)
    expect(groups.rows.map((r) => [r.name, r.amount, r.share, r.expandable, r.expanded])).toEqual([
      ['Food & Dining', '620', '62%', true, false],
      ['Shopping', '250', '25%', false, false],
      ['Utilities', '130', '13%', false, false],
    ])
    expect(groups.rows[0].selection).toMatchObject({ key: 'group:spending:category:1', amount: '620', categoryIDs: [1, 2, 3] })
    expect(groups.rows[0].selection.groupKey).toBeUndefined()
    expect(groups.rows[0].color).toBe('#3B82F6')
    expect(groups.rows[1].selection).toMatchObject({ groupKey: 'category:4' })
    expect(donutModel(groups, 'Spending').slices.map((s) => [s.row.name, s.fraction])).toEqual([
      ['Food & Dining', 0.62], ['Shopping', 0.25], ['Utilities', 0.13],
    ])
  })

  it('replaces the parent with children and direct postings in the chart while its subtotal stays as the list heading', () => {
    const expanded = new Set(['category:1'])
    const groups = breakdownGroups(summary(), 'spending', fx.reportOptions, catalog, expanded)
    expect(groups.rows.map((r) => [r.name, r.amount, r.share, r.depth])).toEqual([
      ['Groceries', '380', '38%', 1],
      ['Restaurants', '210', '21%', 1],
      ['Directly in Food & Dining', '30', '3%', 1],
      ['Shopping', '250', '25%', 0],
      ['Utilities', '130', '13%', 0],
    ])
    expect(groups.listRows.map((r) => [r.name, r.amount, r.share ?? null, r.depth, r.heading ?? false])).toEqual([
      ['Food & Dining', '620', null, 0, true],
      ['Groceries', '380', '38%', 1, false],
      ['Restaurants', '210', '21%', 1, false],
      ['Directly in Food & Dining', '30', '3%', 1, false],
      ['Shopping', '250', '25%', 0, false],
      ['Utilities', '130', '13%', 0, false],
    ])
    expect(groups.listRows[0].selection.categoryIDs).toEqual([1, 2, 3])
    expect(groups.listRows[1].selection).toMatchObject({ groupKey: 'category:2', parentKey: 'category:1' })
    expect(groups.listRows[3].selection).toMatchObject({ key: 'group:spending:direct:category:1', groupKey: 'category:1', parentKey: 'category:1' })
    expect(groups.rows.some((r) => r.name === 'Food & Dining')).toBe(false)
    expect(groups.positiveTotal).toBe('1000')
    expect(groups.negativeTotal).toBe('0')
    expect(donutModel(groups, 'Spending').slices.map((s) => s.row.name)).toEqual([
      'Groceries', 'Restaurants', 'Directly in Food & Dining', 'Shopping', 'Utilities',
    ])
    expect(treemapLayout(groups.listRows, false).map((t) => t.row.name).sort()).toEqual([
      'Directly in Food & Dining', 'Groceries', 'Restaurants', 'Shopping', 'Utilities',
    ])
  })

  it.each([false, true])('splits an expanded Treemap group inside its own rectangle (narrow %s)', (narrow) => {
    const layout = (expanded: Set<string>) => treemapLayout(breakdownGroups(summary(), 'spending', fx.reportOptions, catalog, expanded).listRows, narrow)
    const collapsed = layout(new Set())
    const expanded = layout(new Set(['category:1']))
    const parent = collapsed.find((t) => t.row.name === 'Food & Dining')!
    const parts = expanded.filter((t) => t.row.parentKey === 'category:1')
    expect(parts.map((t) => t.row.name)).toEqual(['Groceries', 'Restaurants', 'Directly in Food & Dining'])
    for (const tile of parts) {
      expect(tile.x).toBeGreaterThanOrEqual(parent.x - 1e-9)
      expect(tile.y).toBeGreaterThanOrEqual(parent.y - 1e-9)
      expect(tile.x + tile.w).toBeLessThanOrEqual(parent.x + parent.w + 1e-9)
      expect(tile.y + tile.h).toBeLessThanOrEqual(parent.y + parent.h + 1e-9)
      expect((tile.w * tile.h) / (parent.w * parent.h)).toBeCloseTo(tile.row.value / 620, 9)
    }
    const others = (tiles: typeof collapsed) => tiles
      .filter((t) => t.row.name === 'Shopping' || t.row.name === 'Utilities')
      .map((t) => [t.row.name, t.x, t.y, t.w, t.h])
    expect(others(expanded)).toEqual(others(collapsed))
  })

  it('leaves the Treemap unchanged when an expanded group has no rectangle to split', () => {
    const report = summary({
      spending: '1000',
      groups: [
        group('category:2', 'Groceries', '0', '100'),
        group('category:3', 'Restaurants', '0', '-100'),
        group('category:4', 'Shopping', '0', '1000'),
      ],
    })
    const expanded = breakdownGroups(report, 'spending', fx.reportOptions, catalog, new Set(['category:1']))
    expect(treemapLayout(expanded.listRows, false).map((t) => [t.row.name, t.x, t.y, t.w, t.h])).toEqual([['Shopping', 0, 0, 100, 100]])
  })

  it('keeps a zero-net parent that has active children visible and expandable', () => {
    const report = summary({
      spending: '1000',
      groups: [
        group('category:2', 'Groceries', '0', '100', '#10B981'),
        group('category:3', 'Restaurants', '0', '-100', '#F59E0B'),
        group('category:4', 'Shopping', '0', '1000', '#EC4899'),
      ],
    })
    const collapsed = breakdownGroups(report, 'spending', fx.reportOptions, catalog)
    expect(collapsed.rows.map((r) => [r.name, r.amount, r.share])).toEqual([
      ['Shopping', '1000', '100%'], ['Food & Dining', '0', null],
    ])
    expect(collapsed.rows[1].expandable).toBe(true)
    const expanded = breakdownGroups(report, 'spending', fx.reportOptions, catalog, new Set(['category:1']))
    expect(expanded.rows.map((r) => [r.name, r.amount, r.share])).toEqual([
      ['Shopping', '1000', '91%'], ['Groceries', '100', '9%'], ['Restaurants', '-100', null],
    ])
    expect(expanded.listRows[0]).toMatchObject({ name: 'Shopping' })
    expect(expanded.listRows[1]).toMatchObject({ name: 'Food & Dining', amount: '0', heading: true })
  })

  it('keeps refunds, missing rates and partial flags under the grouped rules', () => {
    const report = summary({
      spending: '860', spending_complete: false, complete: false,
      missing: [{ currency: 'EUR', income: '0', spending: '20', count: 1 }],
      groups: [
        group('category:1', 'Food & Dining', '0', '20', '#3B82F6'),
        group('category:2', 'Groceries', '0', '300', '#10B981'),
        group('category:3', 'Restaurants', '0', '-60', '#F59E0B'),
        group('category:4', 'Shopping', '0', '250', '#EC4899'),
        group('category:5', 'Utilities', '0', '130', '#8B5CF6'),
      ],
    })
    const collapsed = breakdownGroups(report, 'spending', fx.reportOptions, catalog)
    expect(collapsed.rows.map((r) => [r.name, r.amount, r.negative, r.share])).toEqual([
      ['Food & Dining', '260', false, null], ['Shopping', '250', false, null], ['Utilities', '130', false, null],
    ])
    expect(collapsed).toMatchObject({ sharesAllowed: false, partial: true, positiveTotal: '640', negativeTotal: '0', hasNegative: false })
    const expanded = breakdownGroups(report, 'spending', fx.reportOptions, catalog, new Set(['category:1']))
    expect(expanded.rows.map((r) => [r.name, r.amount, r.negative])).toEqual([
      ['Groceries', '300', false], ['Directly in Food & Dining', '20', false], ['Restaurants', '-60', true],
      ['Shopping', '250', false], ['Utilities', '130', false],
    ])
    expect(expanded).toMatchObject({ positiveTotal: '700', negativeTotal: '-60', hasNegative: true })
  })

  it('keeps merchant and account groupings flat even when categories have parents', () => {
    const merchant = summary({
      group_by: 'merchant', spending: '620',
      groups: [group('merchant:Green Market', 'Green Market', '0', '620', '#6c9cf3')],
    })
    const rows = breakdownGroups(merchant, 'spending', fx.reportOptions, catalog)
    expect(rows.rows.map((r) => [r.name, r.amount, r.expandable])).toEqual([['Green Market', '620', undefined]])
  })
})

describe('grouped Spending/Income trend', () => {
  const trendSummary = summary({
    from: '2026-01-01', to: '2026-03-01', every: 'month', spending: '1000',
    groups: [
      group('category:1', 'Food & Dining', '0', '30', '#3B82F6'),
      group('category:2', 'Groceries', '0', '380', '#10B981'),
      group('category:3', 'Restaurants', '0', '210', '#F59E0B'),
      group('category:4', 'Shopping', '0', '250', '#EC4899'),
      group('category:5', 'Utilities', '0', '130', '#8B5CF6'),
    ],
    trend: [
      bucket('2026-01-01', '2026-02-01', [part('category:1', '10'), part('category:2', '300'), part('category:3', '100'), part('category:4', '150'), part('category:5', '100')], '660'),
      bucket('2026-02-01', '2026-03-01', [part('category:1', '20'), part('category:2', '80'), part('category:3', '110'), part('category:4', '100'), part('category:5', '30')], '340'),
    ],
  })

  it('aggregates each bucket by parent and replaces the parent series when expanded', () => {
    const trend = breakdownTrend(trendSummary, 'spending', fx.reportOptions, 'stacked', true, catalog)
    expect(trend.groups.map((r) => [r.name, r.amount, r.expandable])).toEqual([
      ['Food & Dining', '620', true], ['Shopping', '250', false], ['Utilities', '130', false],
    ])
    expect(trend.buckets[0].parts.map((p) => [p.name, p.amount, p.plot, p.offset])).toEqual([
      ['Food & Dining', '410', 410, 0], ['Shopping', '150', 150, 410], ['Utilities', '100', 100, 560],
    ])
    expect(trend.buckets[1].parts.map((p) => [p.name, p.amount, p.plot, p.offset])).toEqual([
      ['Food & Dining', '210', 210, 0], ['Shopping', '100', 100, 210], ['Utilities', '30', 30, 310],
    ])
    expect(trend.buckets[0].parts[0].selection).toMatchObject({
      name: 'Food & Dining · January 2026', amount: '410', categoryIDs: [1, 2, 3],
      direction: 'spending', from: '2026-01-01', to: '2026-02-01',
    })
    expect(trend.buckets[0].parts[0].selection.groupKey).toBeUndefined()
    expect(trend.groups[0].selection).toMatchObject({ key: 'group:spending:category:1', categoryIDs: [1, 2, 3] })

    const expanded = breakdownTrend(trendSummary, 'spending', fx.reportOptions, 'stacked', true, catalog, new Set(['category:1']))
    expect(expanded.groups.map((r) => [r.name, r.amount, r.depth])).toEqual([
      ['Groceries', '380', 1], ['Restaurants', '210', 1], ['Directly in Food & Dining', '30', 1],
      ['Shopping', '250', 0], ['Utilities', '130', 0],
    ])
    expect(expanded.listRows.map((r) => [r.name, r.depth, r.heading ?? false])).toEqual([
      ['Food & Dining', 0, true], ['Groceries', 1, false], ['Restaurants', 1, false],
      ['Directly in Food & Dining', 1, false], ['Shopping', 0, false], ['Utilities', 0, false],
    ])
    expect(expanded.buckets[0].parts.map((p) => [p.name, p.amount, p.offset])).toEqual([
      ['Groceries', '300', 0], ['Restaurants', '100', 300], ['Directly in Food & Dining', '10', 400],
      ['Shopping', '150', 410], ['Utilities', '100', 560],
    ])
    const groceries = expanded.buckets[0].parts[0]
    expect(groceries.selection).toMatchObject({
      groupKey: 'category:2', parentKey: 'category:1', amount: '300', direction: 'spending', from: '2026-01-01', to: '2026-02-01',
    })
    expect(groceries.selection.categoryIDs).toBeUndefined()
    const direct = expanded.buckets[0].parts.find((p) => p.name === 'Directly in Food & Dining')!
    expect(direct.selection).toMatchObject({ groupKey: 'category:1', parentKey: 'category:1', amount: '10' })
  })

  it('omits a zero-net parent part inside a single bucket but keeps its active children on expand', () => {
    const report = summary({
      from: '2026-01-01', to: '2026-02-01', every: 'month', spending: '500',
      groups: [
        group('category:2', 'Groceries', '0', '100', '#10B981'),
        group('category:3', 'Restaurants', '0', '-100', '#F59E0B'),
        group('category:4', 'Shopping', '0', '500', '#EC4899'),
      ],
      trend: [bucket('2026-01-01', '2026-02-01', [part('category:2', '100'), part('category:3', '-100'), part('category:4', '500')], '500')],
    })
    const collapsed = breakdownTrend(report, 'spending', fx.reportOptions, 'stacked', true, catalog)
    expect(collapsed.groups.map((r) => r.name)).toEqual(['Shopping', 'Food & Dining'])
    expect(collapsed.buckets[0].parts.map((p) => [p.name, p.amount])).toEqual([['Shopping', '500']])
    const expanded = breakdownTrend(report, 'spending', fx.reportOptions, 'stacked', true, catalog, new Set(['category:1']))
    expect(expanded.buckets[0].parts.map((p) => [p.name, p.amount, p.plot])).toEqual([
      ['Shopping', '500', 500], ['Groceries', '100', 100], ['Restaurants', '-100', -100],
    ])
  })
})

describe('grouped Cash Flow side lists and Sankey', () => {
  it('sums each side by parent and replaces the node on expand without moving the others', () => {
    const report = summary({
      income: '3000', spending: '1000', net: '2000',
      groups: [
        group('category:1', 'Food & Dining', '0', '30', '#3B82F6'),
        group('category:2', 'Groceries', '0', '380', '#10B981'),
        group('category:3', 'Restaurants', '0', '210', '#F59E0B'),
        group('category:4', 'Shopping', '0', '250', '#EC4899'),
        group('category:5', 'Utilities', '0', '130', '#8B5CF6'),
      ],
    })
    const collapsed = cashFlowSideGroups(report, 'spending', fx.reportOptions, catalog)
    expect(collapsed.map((r) => [r.name, r.amount, r.expandable, r.expanded])).toEqual([
      ['Food & Dining', '620', true, false], ['Shopping', '250', false, false], ['Utilities', '130', false, false],
    ])
    expect(collapsed[0].selection).toMatchObject({ key: 'spending:category:1', categoryIDs: [1, 2, 3] })
    expect(collapsed[0].selection.groupKey).toBeUndefined()
    expect(collapsed.every((r) => !('count' in r) && r.selection.count === undefined)).toBe(true)

    const sankey = cashFlowSankey(report, fx.reportOptions, catalog)
    expect(sankey.right.map((n) => [n.name, n.amount])).toEqual([
      ['Food & Dining', '620'], ['Shopping', '250'], ['Utilities', '130'], ['Net left', '2000'],
    ])
    expect(sankey.right[0]).toMatchObject({ categoryGroupKey: 'category:1', expandable: true })
    expect(sankey.right[1]).toMatchObject({ categoryGroupKey: 'category:4', expandable: false })
    expect(sankey.right[1].component).toBeUndefined()
    expect(sankey.right[3].categoryGroupKey).toBeUndefined()
    expect(sankey.right[3].expandable).toBeUndefined()

    const expandedRows = cashFlowSideGroups(report, 'spending', fx.reportOptions, catalog, new Set(['category:1']))
    expect(expandedRows.map((r) => [r.name, r.amount, r.depth ?? 0, r.heading ?? false])).toEqual([
      ['Food & Dining', '620', 0, true],
      ['Groceries', '380', 1, false], ['Restaurants', '210', 1, false], ['Directly in Food & Dining', '30', 1, false],
      ['Shopping', '250', 0, false], ['Utilities', '130', 0, false],
    ])
    expect(expandedRows[1].selection).toMatchObject({ key: 'spending:category:2', groupKey: 'category:2', parentKey: 'category:1' })
    expect(expandedRows[3].selection).toMatchObject({ key: 'spending:direct:category:1', groupKey: 'category:1', parentKey: 'category:1' })

    const expandedSankey = cashFlowSankey(report, fx.reportOptions, catalog, new Set(['category:1']))
    expect(expandedSankey.right.map((n) => [n.name, n.amount])).toEqual([
      ['Groceries', '380'], ['Restaurants', '210'], ['Directly in Food & Dining', '30'], ['Shopping', '250'], ['Utilities', '130'], ['Net left', '2000'],
    ])
    expect(expandedSankey.right.some((n) => n.name === 'Food & Dining')).toBe(false)
    expect(expandedSankey.total).toBe(sankey.total)
    expect(expandedSankey.right.slice(0, 3).map((n) => [n.name, n.categoryGroupKey, n.component === true, n.expandable]))
      .toEqual([
        ['Groceries', 'category:1', true, undefined],
        ['Restaurants', 'category:1', true, undefined],
        ['Directly in Food & Dining', 'category:1', true, undefined],
      ])
    expect(expandedSankey.right[3]).toMatchObject({ name: 'Shopping', categoryGroupKey: 'category:4', expandable: false })
    expect(expandedSankey.right[3].component).toBeUndefined()
  })

  it('lists income without its one parent, groups refund parents and keeps net-refund sign and total on both sides', () => {
    const mixedCatalog = categoryCatalog([
      cat(20, 'Income'), cat(21, 'Salary', 20), cat(2, 'Food & Dining'), cat(3, 'Restaurants', 2),
    ])
    const report = summary({
      income: '1500', spending: '100', net: '1400',
      groups: [
        group('category:20', 'Income', '1000', '0'),
        group('category:21', 'Salary', '500', '0'),
        group('category:2', 'Food & Dining', '0', '200'),
        group('category:3', 'Restaurants', '0', '-100'),
      ],
    })
    const income = cashFlowSideGroups(report, 'income', fx.reportOptions, mixedCatalog)
    expect(income.map((r) => [r.name, r.amount, r.expandable])).toEqual([['Income', '1000', false], ['Salary', '500', false]])
    const spending = cashFlowSideGroups(report, 'spending', fx.reportOptions, mixedCatalog)
    expect(spending.map((r) => [r.name, r.amount, r.negative, r.expandable])).toEqual([
      ['Food & Dining', '100', false, true],
    ])
    const sankey = cashFlowSankey(report, fx.reportOptions, mixedCatalog)
    expect(sankey.left.map((n) => [n.name, n.amount, n.selection.kind])).toEqual([['Income', '1000', 'group'], ['Salary', '500', 'group']])
    expect(sankey.right.map((n) => [n.name, n.amount, n.selection.kind])).toEqual([
      ['Food & Dining', '100', 'group'], ['Net left', '1400', 'net'],
    ])
    const expanded = cashFlowSankey(report, fx.reportOptions, mixedCatalog, new Set(['category:2']))
    expect(expanded.left.map((n) => [n.name, n.amount, n.selection.kind])).toEqual([
      ['Income', '1000', 'group'], ['Salary', '500', 'group'], ['Restaurants refunds', '100', 'refund'],
    ])
    expect(expanded.right.map((n) => [n.name, n.amount, n.selection.kind])).toEqual([
      ['Directly in Food & Dining', '200', 'group'], ['Net left', '1400', 'net'],
    ])
    expect(expanded.left[2].selection).toMatchObject({ amount: '-100', groupKey: 'category:3', parentKey: 'category:2', kind: 'refund' })
    expect(expanded.left[2]).toMatchObject({ categoryGroupKey: 'category:2', component: true })
    expect(expanded.left[2].selection.direction).toBe('spending')
    expect(expanded.right.some((n) => n.name === 'Food & Dining')).toBe(false)
    expect(sankey.left[0]).toMatchObject({ name: 'Income', categoryGroupKey: 'category:20', expandable: false })
    expect(sankey.right[0]).toMatchObject({ name: 'Food & Dining', categoryGroupKey: 'category:2', expandable: true })

    const refunded = cashFlowSankey(summary({
      income: '500', spending: '-50', net: '550',
      groups: [group('category:4', 'Shopping', '500', '0'), group('category:2', 'Food & Dining', '0', '100'), group('category:3', 'Restaurants', '0', '-150')],
    }), fx.reportOptions, mixedCatalog)
    expect(refunded.left.map((n) => [n.name, n.amount])).toEqual([['Shopping', '500'], ['Food & Dining refunds', '50']])
    expect(refunded.left[1].selection).toMatchObject({ amount: '-50', categoryIDs: [2, 3], kind: 'refund', direction: 'spending' })
    expect(refunded.left[1]).toMatchObject({ categoryGroupKey: 'category:2', expandable: true })
    const expandedRefund = cashFlowSankey(summary({
      income: '500', spending: '-50', net: '550',
      groups: [group('category:4', 'Shopping', '500', '0'), group('category:2', 'Food & Dining', '0', '100'), group('category:3', 'Restaurants', '0', '-150')],
    }), fx.reportOptions, mixedCatalog, new Set(['category:2']))
    // Expanding a net-refund parent splits the left refund into its own
    // component and leaves the positive direct posting on the right, both
    // still tied to the spending direction of the same parent group.
    expect(expandedRefund.left.map((n) => [n.name, n.amount, n.categoryGroupKey, n.component === true, n.selection.direction])).toEqual([
      ['Shopping', '500', 'category:4', false, 'income'],
      ['Restaurants refunds', '150', 'category:2', true, 'spending'],
    ])
    expect(expandedRefund.right.map((n) => [n.name, n.amount, n.categoryGroupKey, n.component === true])).toEqual([
      ['Directly in Food & Dining', '100', 'category:2', true],
      ['Net left', '550', undefined, false],
    ])
    // Splitting the net refund out shows the gross refund and direct posting
    // on their own sides; both sides still describe the same 650 flow.
    expect(expandedRefund.left.reduce((sum, n) => sum + n.value, 0)).toBe(650)
    expect(expandedRefund.right.reduce((sum, n) => sum + n.value, 0)).toBe(650)
    expect(expandedRefund.total).toBe(650)
    expect(expandedRefund.right.at(-1)!.amount).toBe(refunded.right.at(-1)!.amount)
  })

  it('keeps a zero-net group in the side list so it can still expand', () => {
    const report = summary({
      income: '0', spending: '0', net: '0',
      groups: [
        group('category:2', 'Groceries', '0', '100'),
        group('category:3', 'Restaurants', '0', '-100'),
        group('category:4', 'Shopping', '0', '50'),
      ],
    })
    const rows = cashFlowSideGroups(report, 'spending', fx.reportOptions, catalog)
    expect(rows.map((r) => [r.name, r.amount, r.expandable])).toEqual([
      ['Shopping', '50', false], ['Food & Dining', '0', true],
    ])
    const expanded = cashFlowSideGroups(report, 'spending', fx.reportOptions, catalog, new Set(['category:1']))
    expect(expanded.map((r) => [r.name, r.amount, r.depth ?? 0])).toEqual([
      ['Shopping', '50', 0], ['Food & Dining', '0', 0], ['Groceries', '100', 1], ['Restaurants', '-100', 1],
    ])
  })

  it('leaves merchant and account groupings flat', () => {
    const report = summary({
      group_by: 'merchant',
      groups: [group('merchant:Green Market', 'Green Market', '0', '400'), group('merchant:Nori House', 'Nori House', '0', '100')],
    })
    expect(cashFlowSideGroups(report, 'spending', fx.reportOptions, catalog).map((r) => [r.name, r.expandable])).toEqual([
      ['Green Market', undefined], ['Nori House', undefined],
    ])
    expect(cashFlowSankey(report, fx.reportOptions, catalog).right.map((n) => n.name)).toEqual(['Green Market', 'Nori House', 'Net left'])
  })
})

describe('merged detail queries', () => {
  it('intersects a merged parent with the active category filter and never widens', () => {
    expect(intersectCategoryIDs(EMPTY_REPORT_FILTERS, [1, 2, 3])).toEqual([1, 2, 3])
    expect(intersectCategoryIDs({ ...EMPTY_REPORT_FILTERS, categories: ['category:2'] }, [1, 2, 3])).toEqual([2])
    expect(intersectCategoryIDs({ ...EMPTY_REPORT_FILTERS, categories: ['category:2', 'category:none'] }, [1, 2, 3])).toEqual([2])
    expect(intersectCategoryIDs({ ...EMPTY_REPORT_FILTERS, categories: ['category:none'] }, [1, 2, 3])).toEqual([])

    const base = {
      from: '2026-12-01', to: '2026-12-28', direction: 'spending' as const, groupBy: 'category' as const,
      filter: { accounts: [1], categories: ['category:2', 'category:none'], merchant: 'Nori House', tag: 'trip' },
    }
    expect(detailRequestParams({ ...base, categoryIDs: [2] }, 25, 0)).toMatchObject({
      category_id: '2', account_id: '1', merchant: 'Nori House', tag: 'trip',
    })
    const merged = detailRequestParams({ ...base, categoryIDs: intersectCategoryIDs(base.filter, [1, 2, 3]) }, 25, 0)
    expect(merged.category_id).toBe('2')
    expect(merged).not.toHaveProperty('uncategorized')
    expect(merged).not.toHaveProperty('group_key')
    const empty = detailRequestParams({ ...base, categoryIDs: [] }, 25, 0)
    expect(empty.category_id).toBe('0')
    expect(empty).not.toHaveProperty('uncategorized')
    // Exact selections still send their group_key as before.
    const exact = detailRequestParams({ ...base, groupKey: 'category:2' }, 25, 0)
    expect(exact.group_key).toBe('category:2')
    expect(exact.category_id).toBe('2')
  })
})
