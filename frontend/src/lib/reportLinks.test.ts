import { describe, expect, it } from 'vitest'
import { reportsHref } from './reportLinks'

describe('reportsHref', () => {
  it('links Insights details to the matching Reports tab with an explicit period and grouping', () => {
    expect(reportsHref({
      scope: 'personal',
      choice: { key: 'month' },
      tab: 'cash-flow',
      groupBy: 'category',
    })).toBe('/reports?period=month&tab=cash-flow&group_by=category')
    expect(reportsHref({
      scope: 'personal',
      choice: { key: 'custom', from: '2026-09-05', to: '2026-09-20' },
      tab: 'spending',
      groupBy: 'merchant',
      chart: 'rank',
    })).toBe('/reports?period=custom&from=2026-09-05&to=2026-09-20&tab=spending&group_by=merchant&spending_chart=rank')
    expect(reportsHref({
      scope: 'personal',
      choice: { key: '1y' },
      tab: 'spending',
      groupBy: 'category',
      chart: 'trend',
    })).toBe('/reports?period=1y&tab=spending&group_by=category&spending_chart=trend')
  })

  it('keeps Household links on the household route with categories only', () => {
    expect(reportsHref({
      scope: 'household',
      choice: { key: '6m' },
      tab: 'spending',
      groupBy: 'merchant',
      chart: 'rank',
    })).toBe('/h/reports?period=6m&tab=spending&group_by=category&spending_chart=rank&book=household')
  })
})
