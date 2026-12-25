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
})
