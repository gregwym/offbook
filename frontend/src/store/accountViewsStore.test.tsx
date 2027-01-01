import { act, renderHook, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import {
  accountSettingsView,
  backendReportsFor,
  createBackendReport,
  patchAccountSettings,
  resetAccountBackend,
} from '../test/accountBackend'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL } from '../types/scope'
import { useAccountViews, useAccountViewsStore, useNavOrder } from './accountViewsStore'
import { useAuthStore } from './authStore'
import { defaultNavOrder } from '../lib/navigation'

beforeEach(() => {
  window.localStorage.clear()
  resetAccountBackend()
  useAuthStore.setState({ user: { id: 1, is_admin: true }, hydrated: true })
  useAccountViewsStore.getState().reset()
})

function useViews(userId: number | null, refresh?: 'all' | 'reports') {
  return renderHook(function useProbe() {
    return {
      views: useAccountViews(userId, refresh ? { refreshOnMount: refresh } : undefined),
      personal: useNavOrder(userId, SCOPE_PERSONAL),
      household: useNavOrder(userId, SCOPE_HOUSEHOLD),
    }
  })
}

function legacyOrders(userId: number, scope: string, order: unknown) {
  window.localStorage.setItem(`offbook.nav.order.${userId}.${scope}`, JSON.stringify(order))
}

function legacyReports(userId: number, scope: string, reports: unknown) {
  window.localStorage.setItem(`offbook.reports.saved.${userId}.${scope}`, JSON.stringify(reports))
}

describe('account tab order', () => {
  it('reads both books from the account and normalizes unknown keys', async () => {
    patchAccountSettings(1, {
      nav_order_personal: ['budgets', 'bogus', 'budgets', 'insights', 'settings'],
      nav_order_household: ['goals', 'insights'],
    })
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    expect(result.current.personal).toEqual([
      'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
    ])
    expect(result.current.household).toEqual([
      'goals', 'insights', 'investments', 'reports', 'budgets', 'settings',
    ])
  })

  it('keeps the account order when the browser still holds another order', async () => {
    patchAccountSettings(1, { nav_order_personal: ['budgets', 'insights', 'settings'] })
    legacyOrders(1, 'personal', ['goals', 'insights', 'settings'])
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    expect(result.current.personal).toEqual([
      'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
    ])
    expect(window.localStorage.getItem('offbook.nav.order.1.personal')).toBeNull()
    expect(backendReportsFor(1)).toEqual([])
    expect(accountSettingsView(1).nav_order_personal).toEqual(['budgets', 'insights', 'settings'])
  })

  it('uploads a device order only when that book has none, then clears the browser key', async () => {
    legacyOrders(1, 'personal', ['budgets', 'insights', 'goals', 'settings'])
    legacyOrders(1, 'household', ['insights', 'investments', 'reports', 'budgets', 'goals', 'settings'])
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    expect(result.current.personal).toEqual([
      'budgets', 'insights', 'goals', 'accounts', 'investments', 'reports', 'transactions', 'settings',
    ])
    expect(accountSettingsView(1).nav_order_personal).toEqual(result.current.personal)
    // The household value was the default, so there was nothing to upload.
    expect(accountSettingsView(1).nav_order_household).toBeUndefined()
    expect(result.current.household).toEqual(defaultNavOrder(SCOPE_HOUSEHOLD))
    expect(window.localStorage.getItem('offbook.nav.order.1.personal')).toBeNull()
    expect(window.localStorage.getItem('offbook.nav.order.1.household')).toBeNull()
  })

  it('uploads an order an already-open old page writes to this device before a refresh', async () => {
    const first = useViews(1)
    await waitFor(() => expect(first.result.current.views.ready).toBe(true))
    expect(accountSettingsView(1).nav_order_personal).toBeUndefined()
    first.unmount()

    legacyOrders(1, 'personal', ['budgets', 'insights', 'settings'])
    act(() => useAccountViewsStore.getState().reset())
    const second = useViews(1)
    await waitFor(() => expect(second.result.current.views.ready).toBe(true))
    expect(accountSettingsView(1).nav_order_personal).toEqual([
      'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
    ])
    expect(second.result.current.personal[0]).toBe('budgets')
    expect(window.localStorage.getItem('offbook.nav.order.1.personal')).toBeNull()
  })

  it('keeps the device order for a retry when uploading it fails, and does not pretend it was saved', async () => {
    legacyOrders(1, 'personal', ['budgets', 'insights', 'settings'])
    server.use(http.patch('*/me/settings', () =>
      HttpResponse.json({ error: 'server down', code: 'INTERNAL' }, { status: 500 })))
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    expect(result.current.personal.slice(0, 2)).toEqual(['budgets', 'insights'])
    expect(accountSettingsView(1).nav_order_personal).toBeUndefined()
    expect(window.localStorage.getItem('offbook.nav.order.1.personal')).not.toBeNull()

    server.resetHandlers()
    act(() => useAccountViewsStore.getState().reset())
    const retry = useViews(1)
    await waitFor(() => expect(retry.result.current.views.ready).toBe(true))
    expect(accountSettingsView(1).nav_order_personal).toEqual(result.current.personal)
    expect(window.localStorage.getItem('offbook.nav.order.1.personal')).toBeNull()
  })

  it('saves a moved order for each book and resets the chosen book to default through the account', async () => {
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    await act(async () => {
      await useAccountViewsStore.getState().setNavOrder(1, SCOPE_PERSONAL, [
        'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'budgets', 'settings',
      ])
      await useAccountViewsStore.getState().setNavOrder(1, SCOPE_HOUSEHOLD, [
        'goals', 'insights', 'investments', 'reports', 'budgets', 'settings',
      ])
    })
    expect(accountSettingsView(1).nav_order_personal).toContain('goals')
    expect(accountSettingsView(1).nav_order_household?.slice(0, 1)).toEqual(['goals'])

    await act(async () => {
      await useAccountViewsStore.getState().setNavOrder(1, SCOPE_PERSONAL, null)
    })
    expect(accountSettingsView(1).nav_order_personal).toBeUndefined()
    expect(result.current.personal).toEqual(defaultNavOrder(SCOPE_PERSONAL))
    // Resetting one book leaves the other one alone.
    expect(result.current.household[0]).toBe('goals')
  })

  it('leaves the saved order alone and reports failure when a move cannot be saved', async () => {
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    server.use(http.patch('*/me/settings', () =>
      HttpResponse.json({ error: 'not now', code: 'INTERNAL' }, { status: 500 })))
    await act(async () => {
      await expect(useAccountViewsStore.getState().setNavOrder(1, SCOPE_PERSONAL, ['budgets'])).rejects.toThrow()
    })
    expect(result.current.personal).toEqual(defaultNavOrder(SCOPE_PERSONAL))
    expect(accountSettingsView(1).nav_order_personal).toBeUndefined()
  })
})

describe('account saved reports', () => {
  it('merges old device reports, skips damaged entries and identical copies, and clears the key only after upload', async () => {
    createBackendReport(1, { scope: 'personal', name: 'Groceries', query: 'tab=spending&category_id=1' })
    createBackendReport(1, { scope: 'household', name: 'Shared', query: 'tab=spending' })
    legacyReports(1, 'personal', [
      { name: 'Groceries', query: 'tab=spending&category_id=1' },
      { name: 'Groceries', query: 'tab=spending&category_id=2' },
      { name: 'Dining', query: 'tab=spending&merchant=Tea' },
      { name: '   ', query: 'tab=income' },
      { name: 'No query' },
      null,
      'bad',
    ])
    legacyReports(1, 'household', [
      { name: 'Shared', query: 'tab=spending' },
      { name: 'Shared rent', query: 'tab=spending&category_id=7' },
    ])
    window.localStorage.setItem('offbook.reports.saved.1.personal.tmp', 'x')
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    await waitFor(() => expect(useAccountViewsStore.getState().savedReports).toHaveLength(5))
    const rows = useAccountViewsStore.getState().savedReports
    expect(rows.map((row) => `${row.scope}:${row.name}:${row.query}`).sort()).toEqual([
      'household:Shared rent:tab=spending&category_id=7',
      'household:Shared:tab=spending',
      'personal:Dining:tab=spending&merchant=Tea',
      'personal:Groceries:tab=spending&category_id=1',
      'personal:Groceries:tab=spending&category_id=2',
    ])
    expect(backendReportsFor(1)).toHaveLength(5)
    expect(window.localStorage.getItem('offbook.reports.saved.1.personal')).toBeNull()
    expect(window.localStorage.getItem('offbook.reports.saved.1.household')).toBeNull()
  })

  it('merges reports from two old devices without duplicating one both already had', async () => {
    legacyReports(1, 'personal', [
      { name: 'From A', query: 'tab=spending&category_id=1' },
      { name: 'Both', query: 'tab=income' },
    ])
    const first = useViews(1)
    await waitFor(() => expect(first.result.current.views.ready).toBe(true))
    first.unmount()
    act(() => useAccountViewsStore.getState().reset())

    legacyReports(1, 'personal', [
      { name: 'From B', query: 'tab=spending&category_id=2' },
      { name: 'Both', query: 'tab=income' },
    ])
    const second = useViews(1)
    await waitFor(() => expect(second.result.current.views.ready).toBe(true))
    expect(backendReportsFor(1).map((row) => row.name).sort()).toEqual(['Both', 'From A', 'From B'])
    expect(window.localStorage.getItem('offbook.reports.saved.1.personal')).toBeNull()
  })

  it('keeps the browser reports for another try when one upload fails, and retries without duplicates', async () => {
    legacyReports(1, 'personal', [
      { name: 'Kept one', query: 'tab=spending' },
      { name: 'Failed one', query: 'tab=income' },
    ])
    let attempts = 0
    server.use(http.post('*/me/saved-reports', async ({ request }) => {
      attempts++
      const body = await request.json() as { name: string } & Record<string, unknown>
      if (body.name === 'Failed one') {
        return HttpResponse.json({ error: 'server down', code: 'INTERNAL' }, { status: 500 })
      }
      const { status, row } = createBackendReport(1, body as Record<string, unknown>)
      return HttpResponse.json({ data: row }, { status })
    }))
    const first = useViews(1)
    await waitFor(() => expect(first.result.current.views.ready).toBe(true))
    expect(backendReportsFor(1).map((row) => row.name)).toEqual(['Kept one'])
    expect(window.localStorage.getItem('offbook.reports.saved.1.personal')).not.toBeNull()
    first.unmount()

    // Refresh after the server is back: the already uploaded copy is not made
    // again and the failed one is added and the key is cleared.
    server.resetHandlers()
    act(() => useAccountViewsStore.getState().reset())
    const second = useViews(1)
    await waitFor(() => expect(second.result.current.views.ready).toBe(true))
    expect(attempts).toBe(2)
    expect(backendReportsFor(1).map((row) => row.name).sort()).toEqual(['Failed one', 'Kept one'])
    expect(window.localStorage.getItem('offbook.reports.saved.1.personal')).toBeNull()
  })

  it('picks up reports an already-open old page writes to this device before a refresh', async () => {
    const first = useViews(1)
    await waitFor(() => expect(first.result.current.views.ready).toBe(true))
    first.unmount()
    legacyReports(1, 'personal', [{ name: 'Written by old tab', query: 'tab=spending&period=1y' }])
    act(() => useAccountViewsStore.getState().reset())
    const second = useViews(1)
    await waitFor(() => expect(second.result.current.views.ready).toBe(true))
    expect(backendReportsFor(1).map((row) => row.name)).toEqual(['Written by old tab'])
    expect(window.localStorage.getItem('offbook.reports.saved.1.personal')).toBeNull()
  })

  it('does not bring back a report another device deleted', async () => {
    legacyReports(1, 'personal', [
      { name: 'Kept', query: 'tab=spending' },
      { name: 'Deleted later', query: 'tab=income' },
    ])
    const first = useViews(1)
    await waitFor(() => expect(first.result.current.views.ready).toBe(true))
    first.unmount()
    const deleted = backendReportsFor(1).find((row) => row.name === 'Deleted later')!
    act(() => useAccountViewsStore.getState().reset())
    const onDeviceB = useViews(1)
    await waitFor(() => expect(onDeviceB.result.current.views.ready).toBe(true))
    expect(backendReportsFor(1).map((row) => row.name).sort()).toEqual(['Deleted later', 'Kept'])
    // Delete on device A, then reopen on device B.
    await act(async () => {
      await useAccountViewsStore.getState().deleteReport(1, deleted.id)
    })
    onDeviceB.unmount()
    act(() => useAccountViewsStore.getState().reset())
    const reopened = useViews(1)
    await waitFor(() => expect(reopened.result.current.views.ready).toBe(true))
    expect(backendReportsFor(1).map((row) => row.name)).toEqual(['Kept'])
    expect(useAccountViewsStore.getState().savedReports.map((row) => row.name)).toEqual(['Kept'])
  })

  it('never shows one account the previous account data', async () => {
    createBackendReport(1, { scope: 'personal', name: 'User one view', query: 'tab=spending' })
    patchAccountSettings(1, { nav_order_personal: ['budgets', 'insights', 'settings'] })
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    expect(useAccountViewsStore.getState().savedReports).toHaveLength(1)
    expect(result.current.personal[0]).toBe('budgets')

    useAuthStore.setState({ user: { id: 2, is_admin: false }, hydrated: true })
    await act(async () => {
      await useAccountViewsStore.getState().load(2)
    })
    expect(useAccountViewsStore.getState().userId).toBe(2)
    expect(useAccountViewsStore.getState().status).toBe('ready')
    expect(useAccountViewsStore.getState().savedReports).toEqual([])
    expect(useAccountViewsStore.getState().navOrders).toEqual({ personal: null, household: null })
    expect(result.current.personal).toEqual(defaultNavOrder(SCOPE_PERSONAL))
    expect(backendReportsFor(1)).toHaveLength(1)
    expect(result.current.views.ready).toBe(false)
  })

  it('adds, renames and deletes one row at a time and keeps the list unchanged when a request fails', async () => {
    const { result } = useViews(1)
    await waitFor(() => expect(result.current.views.ready).toBe(true))
    let rowId = 0
    await act(async () => {
      const row = await useAccountViewsStore.getState().createReport(1, {
        scope: 'personal', name: 'Mine', query: 'tab=spending',
      })
      rowId = row.id
    })
    expect(backendReportsFor(1).map((row) => row.name)).toEqual(['Mine'])

    server.use(http.patch('*/me/saved-reports/:id', () =>
      HttpResponse.json({ error: 'nope', code: 'INTERNAL' }, { status: 500 })))
    await act(async () => {
      await expect(useAccountViewsStore.getState().updateReport(1, rowId, { name: 'Renamed' })).rejects.toThrow()
    })
    expect(useAccountViewsStore.getState().savedReports.map((row) => row.name)).toEqual(['Mine'])
    expect(backendReportsFor(1).map((row) => row.name)).toEqual(['Mine'])

    server.resetHandlers()
    await act(async () => {
      await useAccountViewsStore.getState().updateReport(1, rowId, { name: 'Renamed' })
    })
    expect(backendReportsFor(1).map((row) => row.name)).toEqual(['Renamed'])

    server.use(http.delete('*/me/saved-reports/:id', () =>
      HttpResponse.json({ error: 'nope', code: 'INTERNAL' }, { status: 500 })))
    await act(async () => {
      await expect(useAccountViewsStore.getState().deleteReport(1, rowId)).rejects.toThrow()
    })
    expect(useAccountViewsStore.getState().savedReports).toHaveLength(1)
    server.resetHandlers()
    await act(async () => {
      await useAccountViewsStore.getState().deleteReport(1, rowId)
    })
    expect(useAccountViewsStore.getState().savedReports).toEqual([])
    expect(backendReportsFor(1)).toEqual([])
  })
})
