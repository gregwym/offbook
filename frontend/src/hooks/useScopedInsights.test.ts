// One failing source inside the Insights fan-out must not blank the whole page
// (#266): budget spending and recurring charges only fail in their own card.
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { createElement, type ReactNode } from 'react'
import { renderHook, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import { useScopeStore } from '../store/scopeStore'
import { useScopedInsights } from './useScopedInsights'
import * as fx from '../test/fixtures'

const API = '/api/v1'
const wrapper = ({ children }: { children: ReactNode }) => createElement(MemoryRouter, null, children)
const renderInsights = () => renderHook(() => useScopedInsights(), { wrapper })

// Ready, with the slow recurring read (#814) settled.
function settled(result: { current: ReturnType<typeof useScopedInsights> }) {
  return waitFor(() => {
    expect(result.current.state).toBe('ready')
    if (result.current.state === 'ready') expect(result.current.data.recurring).not.toBeNull()
  })
}

describe('useScopedInsights (personal scope)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('stays in loading state until scope hydrates', () => {
    useScopeStore.setState({ hydrated: false })
    const { result } = renderInsights()
    expect(result.current.state).toBe('loading')
  })

  it('surfaces an error state on a network failure', async () => {
    server.use(http.get(`${API}/dashboard/summary`, () => HttpResponse.error()))
    const { result } = renderInsights()
    await waitFor(() => expect(result.current.state).toBe('error'))
  })

  it('surfaces an error state with the backend message on a 404', async () => {
    server.use(
      http.get(`${API}/dashboard/allocation`, () =>
        HttpResponse.json({ error: 'not found', code: 'NOT_FOUND' }, { status: 404 }),
      ),
    )
    const { result } = renderInsights()
    await waitFor(() => expect(result.current.state).toBe('error'))
    if (result.current.state === 'error') {
      expect(result.current.error).toBe('not found')
    }
  })

  // #1174: putting off or pausing a reminder does not bring the data back.
  it.each([
    ['paused', { sync_paused: true }],
    ['put off', { reauth_reminder_days: 30, last_complete_sync_at: new Date().toISOString() }],
  ])('still counts a stopped bank whose reminder is %s as out of reach', async (_, over) => {
    server.use(
      http.get(`${API}/accounts`, () => HttpResponse.json({ data: [{ ...fx.account1, plaid_item_id: 'item-1' }], total: 1 })),
      http.get(`${API}/plaid/items`, () => HttpResponse.json({
        data: [{ id: 1, user_id: 1, plaid_item_id: 'item-1', status: 'active', last_sync_status: 'reauth_required', created_at: '', updated_at: '', ...over }],
        total: 1,
      })),
    )
    const { result } = renderInsights()
    await settled(result)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.bank_disconnected).toBe(true)
  })

  it('drops the recurring band instead of failing the whole page when recurring errors (#368)', async () => {
    server.use(http.get(`${API}/dashboard/recurring`, () => HttpResponse.json({ error: 'boom' }, { status: 500 })))
    const { result } = renderInsights()
    await settled(result)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(result.current.data.recurring).toEqual([])
    expect(result.current.data.recurring_failed).toBe(true)
  })

  it('returns the full computed shape on full success', async () => {
    const { result } = renderInsights()
    await settled(result)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    const { data } = result.current
    expect(data.scope).toBe('personal')
    expect(data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(data.allocation).toEqual(fx.allocation)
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
        own: true,
      },
    ])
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
    const { result } = renderInsights()
    await waitFor(() => expect(result.current.state).toBe('ready'))
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(result.current.data.recurring).toBeNull()
    release()
    await settled(result)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.recurring).toEqual(fx.recurring)
  })

  it('shows the other cards before the slow summary arrives, then fills its figures in (#1287)', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(
      http.get(`${API}/dashboard/summary`, async () => {
        await gate
        return HttpResponse.json({ data: fx.dashboardSummary })
      }),
    )
    const { result } = renderInsights()
    await waitFor(() => expect(result.current.state).toBe('ready'))
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.summaryReady).toBe(false)
    expect(result.current.data.allocation).toEqual(fx.allocation)
    expect(result.current.data.accounts).toHaveLength(1)
    release()
    await waitFor(() => {
      expect(result.current.state === 'ready' && result.current.data.summaryReady).toBe(true)
    })
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.net_worth).toBe(fx.dashboardSummary.net_worth)
    expect(result.current.data.history_from).toBe(fx.dashboardSummary.history_from)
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

  it('asks every report for the shared book and lists the shared accounts and the reader’s own that are not shared', async () => {
    server.use(http.get(`${API}/accounts`, () => HttpResponse.json({ data: [fx.account1, { ...fx.account1, id: 9, name: 'Private Cash' }], total: 2 })))
    const asked: string[] = []
    const record = ({ request }: { request: Request }) => {
      const url = new URL(request.url)
      asked.push(`${url.pathname.replace('/api/v1', '')} ${url.searchParams.get('scope')}`)
    }
    server.events.on('request:start', record)
    const { result } = renderInsights()
    await settled(result)
    server.events.removeListener('request:start', record)
    if (result.current.state !== 'ready') throw new Error('unreachable')
    expect(result.current.data.accounts).toEqual([
      expect.objectContaining({ id: 1, name: 'Checking', balance_checked_on: '2026-07-01', institution: 'Manual', own: true }),
    ])
    expect(result.current.data.unshared.map((a) => a.name)).toEqual(['Private Cash'])
    const books = asked.filter((r) => /^\/(dashboard|savings-goals)/.test(r))
    expect(books).toHaveLength(6)
    expect(books.filter((r) => !r.endsWith(' household'))).toEqual([])
  })

  it('has nothing to load without a household', () => {
    useScopeStore.setState({ householdId: null })
    const { result } = renderInsights()
    expect(result.current.householdMissing).toBe(true)
    expect(result.current.state).toBe('loading')
  })
})
