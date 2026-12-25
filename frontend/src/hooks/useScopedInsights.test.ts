// One failing source inside the Insights fan-out must not blank the whole page
// (#266): budget spending and the depth bands only fail in their own card.
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { renderHook, waitFor } from '@testing-library/react'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import { useScopeStore } from '../store/scopeStore'
import { useScopedInsights } from './useScopedInsights'
import * as fx from '../test/fixtures'

const API = '/api/v1'

// Ready with every depth band (#814) settled.
function settled(result: { current: ReturnType<typeof useScopedInsights> }) {
  return waitFor(() => {
    expect(result.current.state).toBe('ready')
    if (result.current.state === 'ready') expect(result.current.data.pending.size).toBe(0)
  })
}

describe('useScopedInsights (personal scope)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('stays in loading state until scope hydrates', () => {
    useScopeStore.setState({ hydrated: false })
    const { result } = renderHook(() => useScopedInsights())
    expect(result.current.state).toBe('loading')
  })

  it('surfaces an error state on a network failure', async () => {
    server.use(http.get(`${API}/dashboard/summary`, () => HttpResponse.error()))
    const { result } = renderHook(() => useScopedInsights())
    await waitFor(() => expect(result.current.state).toBe('error'))
  })

  it('surfaces an error state with the backend message on a 404', async () => {
    server.use(
      http.get(`${API}/dashboard/net-worth`, () =>
        HttpResponse.json({ error: 'not found', code: 'NOT_FOUND' }, { status: 404 }),
      ),
    )
    const { result } = renderHook(() => useScopedInsights())
    await waitFor(() => expect(result.current.state).toBe('error'))
    if (result.current.state === 'error') {
      expect(result.current.error).toBe('not found')
    }
  })

  it('leaves the budgets band empty when spending fails (partial success)', async () => {
    server.use(http.get(`${API}/budgets/spend`, () => HttpResponse.json({ error: 'boom' }, { status: 500 })))
    const { result } = renderHook(() => useScopedInsights())
    await waitFor(() => expect(result.current.state).toBe('ready'))
    if (result.current.state !== 'ready') throw new Error('unreachable')
    // The page still surfaces the other four bands — this is the assertion
    // that would have caught #266: one broken fan-out call degrades its own
    // band, it doesn't blank the page.
    expect(result.current.data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(result.current.data.budgets).toEqual([])
    expect([...result.current.data.failed]).toEqual(['budgets'])
  })

  it('drops the spending-depth bands instead of failing the whole page when category-trend errors (#367)', async () => {
    server.use(
      http.get(`${API}/dashboard/category-trend`, () => HttpResponse.json({ error: 'boom' }, { status: 500 })),
    )
    const { result } = renderHook(() => useScopedInsights())
    await settled(result)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(result.current.data.category_trend).toEqual([])
    expect([...result.current.data.failed]).toEqual(['category_trend'])
    // Sibling fan-out calls (top merchants, cash flow) still succeed.
    expect(result.current.data.top_merchants).toEqual(fx.topMerchants)
    expect(result.current.data.cash_flow).toEqual(fx.cashFlow)
  })

  it('drops the recurring band instead of failing the whole page when recurring errors (#368)', async () => {
    server.use(http.get(`${API}/dashboard/recurring`, () => HttpResponse.json({ error: 'boom' }, { status: 500 })))
    const { result } = renderHook(() => useScopedInsights())
    await settled(result)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(result.current.data.recurring).toEqual([])
    // Sibling fan-out calls still succeed.
    expect(result.current.data.category_trend).toEqual(fx.categoryTrend)
  })

  it('returns the full computed shape on full success', async () => {
    const { result } = renderHook(() => useScopedInsights())
    await settled(result)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    const { data } = result.current
    expect(data.scope).toBe('personal')
    expect(data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(data.income).toBe(fx.dashboardSummary.income)
    expect(data.spending).toBe(fx.dashboardSummary.spending)
    expect(data.by_category).toEqual(fx.spendByCategory)
    expect(data.net_worth_trend).toEqual(fx.netWorthTrend)
    expect(data.allocation).toEqual(fx.allocation)
    expect(data.budgets).toEqual([{ ...fx.budgetSpend1, category_name: fx.categoryGroceries.name }])
    expect(data.goals).toEqual(fx.goals)
    expect(data.accounts).toEqual([
      {
        id: fx.account1.id,
        name: fx.account1.name,
        account_type: fx.account1.account_type,
        currency: fx.account1.currency,
        balance: fx.account1.balance,
        balance_complete: true,
        institution: 'Manual',
        needs_attention: false,
      },
    ])
    expect(data.category_trend).toEqual(fx.categoryTrend)
    expect(data.top_merchants).toEqual(fx.topMerchants)
    expect(data.cash_flow).toEqual(fx.cashFlow)
    expect(data.recurring).toEqual(fx.recurring)
  })

  it('shows the page before the slow recurring read returns (#814)', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(
      http.get(`${API}/dashboard/recurring`, async () => {
        await gate
        return HttpResponse.json({ data: fx.recurring, total: fx.recurring.length })
      }),
    )
    const { result } = renderHook(() => useScopedInsights())
    await waitFor(() => {
      expect(result.current.state).toBe('ready')
      if (result.current.state === 'ready') expect([...result.current.data.pending]).toEqual(['recurring'])
    })
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(result.current.data.cash_flow).toEqual(fx.cashFlow)
    expect(result.current.data.recurring).toEqual([])
    release()
    await settled(result)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.recurring).toEqual(fx.recurring)
  })

  afterEach(() => {
    server.resetHandlers()
  })
})

describe('useScopedInsights (household scope)', () => {
  beforeEach(() => {
    resetStores()
    useScopeStore.setState({ active: 'household', available: ['personal', 'household'], householdId: 10 })
  })

  it('asks every report for the shared book and lists the shared accounts', async () => {
    const asked: string[] = []
    const record = ({ request }: { request: Request }) => {
      const url = new URL(request.url)
      asked.push(`${url.pathname.replace('/api/v1', '')} ${url.searchParams.get('scope')}`)
    }
    server.events.on('request:start', record)
    const { result } = renderHook(() => useScopedInsights())
    await settled(result)
    server.events.removeListener('request:start', record)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.accounts).toEqual([
      expect.objectContaining({ id: 1, name: 'Checking', balance_checked_on: '2026-07-01', institution: null }),
    ])
    const books = asked.filter((r) => /^\/(dashboard|budgets|savings-goals)/.test(r))
    expect(books).toHaveLength(11)
    expect(books.filter((r) => !r.endsWith(' household'))).toEqual([])
    // A member's own account list never feeds the shared page.
    expect(asked.some((r) => r.startsWith('/accounts '))).toBe(false)
  })

  it('has nothing to load without a household', () => {
    useScopeStore.setState({ householdId: null })
    const { result } = renderHook(() => useScopedInsights())
    expect(result.current.householdMissing).toBe(true)
    expect(result.current.state).toBe('loading')
  })
})
