// #641, #1098: a bank that waits for a new sign-in is named on every personal
// page, with the way to fix it, and can be put away.
import { act, fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import { useAuthStore } from '../store/authStore'
import { useReconnectStore } from '../store/reconnectStore'
import { renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import type { PlaidItem } from '../types/plaid'
import { ReconnectBanner } from './ReconnectBanner'

const API = '/api/v1'

function item(id: number, name: string, status: PlaidItem['last_sync_status']): PlaidItem {
  return {
    id,
    user_id: 1,
    plaid_item_id: `item-${id}`,
    institution_name: name,
    status: 'active',
    last_sync_status: status,
    last_synced_at: new Date(new Date().getFullYear(), 11, 20, 9).toISOString(),
    last_sync_error: 'ITEM_LOGIN_REQUIRED: the login details of this item have changed',
    unresolved_sync_errors: 0,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
  }
}

const inDays = (days: number) => new Date(Date.now() + days * 86_400_000).toISOString()
const until = (it: PlaidItem, days: number): PlaidItem => ({ ...it, consent_expires_at: inDays(days) })

function serveItems(...items: PlaidItem[]) {
  server.use(http.get(`${API}/plaid/items`, () => HttpResponse.json({ data: items, total: items.length })))
}

const show = async (path = '/insights') => {
  const page = renderPage(<ReconnectBanner />, path)
  await act(() => useReconnectStore.getState().load())
  return page.container
}

describe('ReconnectBanner', () => {
  beforeEach(() => {
    resetStores()
    window.localStorage.clear()
  })

  it('says nothing when every linked bank works', async () => {
    serveItems(item(1, 'Chase', 'ok'))
    expect(await show()).toBeEmptyDOMElement()
  })

  it('names the bank, its last sync and the way to fix it in one line', async () => {
    serveItems(item(1, 'Chase', 'reauth_required'), item(2, 'Ally', 'ok'))
    await show()
    expect(screen.getByRole('status')).toHaveTextContent(/^Chase · Last sync Dec 20Reconnect$/)
    expect(screen.getByRole('link', { name: 'Reconnect' })).toHaveAttribute('href', '/settings/institutions')
    expect(screen.queryByText(/ITEM_LOGIN_REQUIRED/)).not.toBeInTheDocument()
  })

  it('counts several banks instead of naming one', async () => {
    serveItems(item(1, 'Chase', 'reauth_required'), item(2, 'Ally', 'reauth_required'))
    await show('/transactions')
    expect(screen.getByRole('status')).toHaveTextContent('2 banks stopped updating')
  })

  it('stays closed until another bank stops, or the same one stops again', async () => {
    serveItems(item(1, 'Chase', 'reauth_required'))
    const page = await show()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(page).toBeEmptyDOMElement()
    expect(window.localStorage.getItem('offbook.reconnect.closed')).toBe('[1]')
    const again = async (...items: PlaidItem[]) => {
      serveItems(...items)
      await act(() => useReconnectStore.getState().load())
    }
    await again(item(1, 'Chase', 'reauth_required'))
    expect(page).toBeEmptyDOMElement()
    await again(item(1, 'Chase', 'reauth_required'), item(2, 'Ally', 'reauth_required'))
    expect(screen.getByRole('status')).toHaveTextContent('2 banks stopped updating')

    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    await again(item(1, 'Chase', 'ok'), item(2, 'Ally', 'reauth_required'))
    expect(page).toBeEmptyDOMElement()
    await again(item(1, 'Chase', 'reauth_required'), item(2, 'Ally', 'reauth_required'))
    expect(screen.getByRole('status')).toBeVisible()
  })

  it('warns two weeks before access expires, and not earlier or without a date', async () => {
    serveItems(until(item(1, 'Chase', 'ok'), 15), item(2, 'Ally', 'error'))
    const page = await show()
    expect(page).toBeEmptyDOMElement()
    serveItems(until(item(1, 'Chase', 'ok'), 13), item(2, 'Ally', 'error'))
    await act(() => useReconnectStore.getState().load())
    expect(screen.getByRole('status')).toHaveTextContent(/^Chase · Access expires \w+ \d+(, \d+)?Reconnect$/)
    serveItems(until(item(1, 'Chase', 'ok'), 13), until(item(2, 'Ally', 'error'), 2))
    await act(() => useReconnectStore.getState().load())
    expect(screen.getByRole('status')).toHaveTextContent('2 banks need you to sign in again soon')
  })

  it('says when access expired, and puts banks that stopped first', async () => {
    serveItems(until(item(1, 'Chase', 'ok'), 3), until(item(2, 'Ally', 'ok'), -1))
    await show()
    expect(screen.getByRole('status')).toHaveTextContent(/^Ally · Access expired /)
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.getByRole('status')).toHaveTextContent(/^Chase · Access expires /)
  })

  it('says it again when a bank stops after its early notice was closed, or gets a new date', async () => {
    const soon = until(item(1, 'Chase', 'ok'), 3)
    serveItems(soon)
    const page = await show()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    await act(() => useReconnectStore.getState().load())
    expect(page).toBeEmptyDOMElement()
    serveItems({ ...soon, last_sync_status: 'reauth_required' })
    await act(() => useReconnectStore.getState().load())
    expect(screen.getByRole('status')).toHaveTextContent(/^Chase · Last sync /)
    serveItems(until(soon, 180))
    await act(() => useReconnectStore.getState().load())
    expect(page).toBeEmptyDOMElement()
    serveItems(until(soon, 5))
    await act(() => useReconnectStore.getState().load())
    expect(screen.getByRole('status')).toHaveTextContent(/^Chase · Access expires /)
  })

  it('leaves out a connection a newer one replaced', async () => {
    serveItems({ ...until(item(1, 'Chase', 'ok'), 3), replaced: true })
    expect(await show()).toBeEmptyDOMElement()
  })

  it('shows the next user of the tab no bank of the last one', async () => {
    serveItems(item(1, 'Chase', 'reauth_required'))
    const page = await show()
    expect(screen.getByRole('status')).toBeVisible()
    await act(async () => {
      const late = useReconnectStore.getState().load()
      useAuthStore.setState({ user: null })
      useAuthStore.setState({ user: { id: 2, is_admin: false } })
      await late
    })
    expect(page).toBeEmptyDOMElement()
  })

  it('stays out of the linked institutions, which have the button for it, and of the household', async () => {
    serveItems(item(1, 'Chase', 'reauth_required'))
    expect(await show('/settings/institutions')).toBeEmptyDOMElement()
    setHouseholdScope(1)
    expect(await show('/h/insights')).toBeEmptyDOMElement()
  })

  it('says nothing when the banks cannot be read', async () => {
    server.use(http.get(`${API}/plaid/items`, () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })))
    expect(await show()).toBeEmptyDOMElement()
  })

  // #1174: the connection's own pause and delay decide whether to ask.
  const ago = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString()
  const delayed = (it: PlaidItem, days: number, synced: number): PlaidItem =>
    ({ ...it, reauth_reminder_days: days, last_complete_sync_at: ago(synced) })

  it('leaves out a paused connection and one whose delay has not passed, and keeps the rest', async () => {
    const paused = { ...item(1, 'Chase', 'reauth_required'), sync_paused: true }
    const waiting = delayed(item(2, 'Ally', 'reauth_required'), 7, 6)
    serveItems(paused, waiting)
    const page = await show()
    expect(page).toBeEmptyDOMElement()
    serveItems(paused, delayed(item(2, 'Ally', 'reauth_required'), 7, 8))
    await act(() => useReconnectStore.getState().load())
    expect(screen.getByRole('status')).toHaveTextContent(/^Ally · Last sync /)
  })

  it('does not let an early or expired access notice pass a pause or a delay', async () => {
    serveItems(
      { ...until(item(1, 'Chase', 'ok'), 3), sync_paused: true },
      { ...until(item(2, 'Ally', 'ok'), -1), sync_paused: true },
      delayed(until(item(3, 'Citi', 'reauth_required'), 3), 30, 1),
      delayed(until(item(4, 'USAA', 'ok'), -1), 30, 1),
    )
    expect(await show()).toBeEmptyDOMElement()
  })

  it('stays closed through a pause or a longer delay of the same stop', async () => {
    const stopped = delayed(item(1, 'Chase', 'reauth_required'), 0, 8)
    serveItems(stopped)
    const page = await show()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    for (const next of [{ ...stopped, sync_paused: true }, { ...stopped, reauth_reminder_days: 30 }, stopped]) {
      serveItems(next)
      await act(() => useReconnectStore.getState().load())
      expect(page).toBeEmptyDOMElement()
    }
  })

  it('keeps the newest read when an older one answers last', async () => {
    let release = () => {}
    const held = new Promise<void>((resolve) => { release = resolve })
    let reads = 0
    server.use(http.get(`${API}/plaid/items`, async () => {
      if (reads++ === 0) {
        await held
        return HttpResponse.json({ data: [item(1, 'Chase', 'reauth_required')], total: 1 })
      }
      return HttpResponse.json({ data: [{ ...item(1, 'Chase', 'reauth_required'), sync_paused: true }], total: 1 })
    }))
    const page = renderPage(<ReconnectBanner />, '/insights').container
    await act(async () => {
      const older = useReconnectStore.getState().load()
      await useReconnectStore.getState().load()
      release()
      await older
    })
    expect(page).toBeEmptyDOMElement()
  })
})
