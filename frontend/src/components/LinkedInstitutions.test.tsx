// #1174: each connection can pause its automatic sync and put off the
// reminder to sign in again. What is saved is what the server confirmed.
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { server } from '../test/server'
import { resetStores, renderPage } from '../test/testUtils'
import type { PlaidItem } from '../types/plaid'
import { LinkedInstitutions } from './LinkedInstitutions'

vi.mock('react-plaid-link', () => ({ usePlaidLink: () => ({ open: () => {}, ready: false }) }))

const API = '/api/v1'
const ago = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString()

function item(id: number, name: string, over: Partial<PlaidItem> = {}): PlaidItem {
  return {
    id,
    user_id: 1,
    plaid_item_id: `item-${id}`,
    institution_name: name,
    status: 'active',
    last_sync_status: 'ok',
    last_synced_at: ago(1),
    last_complete_sync_at: ago(8),
    sync_paused: false,
    reauth_reminder_days: 0,
    unresolved_sync_errors: 0,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...over,
  }
}

let items: PlaidItem[]
let writes: Array<{ id: string; body: unknown }>

function serve(...list: PlaidItem[]) {
  items = list
  writes = []
  server.use(
    http.get(`${API}/plaid/items`, () => HttpResponse.json({ data: items, total: items.length })),
    http.patch(`${API}/plaid/items/:id/preferences`, async ({ params, request }) => {
      const body = (await request.json()) as Partial<PlaidItem>
      writes.push({ id: String(params.id), body })
      items = items.map((it) => (it.plaid_item_id === params.id ? { ...it, ...body } : it))
      return HttpResponse.json({ data: items.find((it) => it.plaid_item_id === params.id) })
    }),
  )
}

const row = (name: string) => within(screen.getByRole('group', { name }))
const show = async () => {
  renderPage(<LinkedInstitutions />, '/settings/institutions')
  await screen.findByRole('group', { name: 'Example Bank' })
}

describe('LinkedInstitutions sync preferences', () => {
  beforeEach(() => resetStores())

  it('pauses one connection in one click, keeps the last successful sync, and resumes', async () => {
    serve(item(1, 'Example Bank', { last_sync_status: 'reauth_required' }), item(2, 'Other Bank'))
    await show()
    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Pause auto-sync for Example Bank' }))
    expect(await row('Example Bank').findByText('Paused')).toBeVisible()
    expect(writes).toEqual([{ id: 'item-1', body: { sync_paused: true } }])
    expect(row('Example Bank').getByText(/Last successful sync/)).toBeVisible()
    expect(row('Example Bank').queryByText(/Your bank needs you to sign in again/)).toBeNull()
    expect(row('Example Bank').getByRole('button', { name: 'Reauthorize Example Bank' })).not.toHaveClass('btn-primary')
    expect(row('Example Bank').getByRole('button', { name: 'Disconnect Example Bank' })).toBeEnabled()
    expect(row('Other Bank').queryByText('Paused')).toBeNull()

    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Resume auto-sync for Example Bank' }))
    await waitFor(() => expect(row('Example Bank').queryByText('Paused')).toBeNull())
    expect(writes[1]).toEqual({ id: 'item-1', body: { sync_paused: false } })
    expect(row('Example Bank').getByText(/Your bank needs you to sign in again/)).toBeVisible()
  })

  it('keeps manual Sync for a paused connection that works', async () => {
    serve(item(1, 'Example Bank', { sync_paused: true }))
    await show()
    expect(row('Example Bank').getByRole('button', { name: 'Sync Example Bank' })).toBeEnabled()
    expect(row('Example Bank').getByText(/Auto-sync is paused/)).toBeVisible()
  })

  it('saves a number of days and says when the reminder is due', async () => {
    serve(item(1, 'Example Bank', { last_sync_status: 'reauth_required' }))
    await show()
    const days = screen.getByRole('textbox', { name: 'Reminder days for Example Bank' })
    expect(days).toHaveValue('0')
    fireEvent.change(days, { target: { value: '30' } })
    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Save reminder days for Example Bank' }))
    expect(await row('Example Bank').findByText('Saved')).toBeVisible()
    expect(writes).toEqual([{ id: 'item-1', body: { reauth_reminder_days: 30 } }])
    expect(row('Example Bank').getByText(/Reminder after/)).toBeVisible()
    expect(row('Example Bank').queryByText(/Your bank needs you to sign in again/)).toBeNull()
    expect(row('Example Bank').getByRole('button', { name: 'Reauthorize Example Bank' })).not.toHaveClass('btn-primary')
    expect(screen.getByText(/0 reminds you as soon as/)).toHaveTextContent(/stays out of date/)

    // Back to 0 takes effect at once.
    fireEvent.change(days, { target: { value: '0' } })
    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Save reminder days for Example Bank' }))
    expect(await row('Example Bank').findByText(/Your bank needs you to sign in again/)).toBeVisible()
  })

  it.each(['', '-1', '1.5', 'soon'])('does not send %j days', async (value) => {
    serve(item(1, 'Example Bank'))
    await show()
    fireEvent.change(screen.getByRole('textbox', { name: 'Reminder days for Example Bank' }), { target: { value } })
    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Save reminder days for Example Bank' }))
    expect(row('Example Bank').getByRole('alert')).toHaveTextContent('whole number')
    expect(writes).toEqual([])
  })

  it('does not show a failed save as done, and can try again', async () => {
    serve(item(1, 'Example Bank'))
    await show()
    server.use(http.patch(`${API}/plaid/items/:id/preferences`, () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 }), { once: true }))
    const days = screen.getByRole('textbox', { name: 'Reminder days for Example Bank' })
    fireEvent.change(days, { target: { value: '7' } })
    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Save reminder days for Example Bank' }))
    expect(await row('Example Bank').findByRole('alert')).toHaveTextContent(/Couldn’t save/)
    expect(row('Example Bank').queryByText('Saved')).toBeNull()
    expect(days).toHaveValue('7')
    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Save reminder days for Example Bank' }))
    expect(await row('Example Bank').findByText('Saved')).toBeVisible()
    expect(row('Example Bank').queryByRole('alert')).toBeNull()
  })

  it('does not let a list read before the save undo the pause', async () => {
    serve(item(1, 'Example Bank'))
    await show()
    let release = () => {}
    const held = new Promise<void>((resolve) => { release = resolve })
    const before = items
    let reads = 0
    server.use(
      http.post(`${API}/plaid/items/:id/sync`, () => new HttpResponse(null, { status: 204 })),
      http.get(`${API}/plaid/items`, async () => {
        if (reads++ > 0) return HttpResponse.json({ data: items, total: items.length })
        await held
        return HttpResponse.json({ data: before, total: before.length })
      }),
    )
    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Sync Example Bank' }))
    await waitFor(() => expect(reads).toBe(1))
    fireEvent.click(row('Example Bank').getByRole('button', { name: 'Pause auto-sync for Example Bank' }))
    expect(await row('Example Bank').findByText('Paused')).toBeVisible()
    release()
    await waitFor(() => expect(row('Example Bank').getByRole('button', { name: 'Sync Example Bank' })).toBeEnabled())
    expect(row('Example Bank').getByText('Paused')).toBeVisible()
  })

  it('offers no sync preferences for a disconnected connection', async () => {
    serve(item(1, 'Example Bank', { last_sync_status: 'disconnected' }))
    await show()
    expect(row('Example Bank').queryByRole('button', { name: /auto-sync/ })).toBeNull()
    expect(row('Example Bank').queryByRole('textbox')).toBeNull()
  })

  it.each([
    ['a delayed sign-in', { last_sync_status: 'reauth_required', reauth_reminder_days: 30 }],
    ['a paused connection', { sync_paused: true }],
  ] as const)('does not urge a new sign-in for %s whose access ran out', async (_, over) => {
    serve(item(1, 'Example Bank', { consent_expires_at: ago(1), ...over }))
    await show()
    expect(row('Example Bank').getByText(/Access expired/)).toBeVisible()
    expect(row('Example Bank').queryByText(/Reauthorize to keep it updating/)).toBeNull()
    expect(row('Example Bank').getByRole('button', { name: 'Reauthorize Example Bank' })).not.toHaveClass('btn-primary')
  })

  // Access can run out before a sync says the bank wants a new sign-in.
  it('reads not updating when access ran out, the last sync said ok and the delay has not passed', async () => {
    serve(item(1, 'Example Bank', { consent_expires_at: ago(0.1), last_complete_sync_at: ago(2), last_synced_at: ago(2), reauth_reminder_days: 7 }))
    await show()
    expect(row('Example Bank').getByText(/Not updating until you sign in again/)).toHaveTextContent(/Last successful sync .+ · Reminder after /)
    expect(row('Example Bank').queryByText(/^Synced/)).toBeNull()
    expect(row('Example Bank').getByRole('button', { name: 'Reauthorize Example Bank' })).not.toHaveClass('btn-primary')
    expect(row('Example Bank').getByRole('button', { name: 'Sync Example Bank' })).toBeEnabled()
  })

  it('says to sign in again when a paused connection that says ok has lost access', async () => {
    serve(item(1, 'Example Bank', { consent_expires_at: ago(0.1), sync_paused: true }))
    await show()
    expect(row('Example Bank').getByText(/Auto-sync is paused · Sign in again to sync/)).toBeVisible()
  })

  it('keeps another failure and adds the reminder date while a sign-in waits', async () => {
    serve(item(1, 'Example Bank', { consent_expires_at: ago(0.1), last_complete_sync_at: ago(2), reauth_reminder_days: 7, last_sync_status: 'error', last_sync_error: 'boom' }))
    await show()
    expect(row('Example Bank').getByText(/Last sync failed/)).toHaveTextContent(/Reminder after .+boom/)
  })
})
