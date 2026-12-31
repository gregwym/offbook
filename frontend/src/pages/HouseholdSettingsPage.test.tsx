import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import { HouseholdSettingsPage } from './HouseholdSettingsPage'

describe('HouseholdSettingsPage smoke', () => {
  beforeEach(() => {
    resetStores()
    setHouseholdScope(10)
  })

  it('renders household settings without a stuck loading state or error banner', async () => {
    renderPage(<HouseholdSettingsPage />)
    await expectHealthySmoke()
  })

  it('deletes the household it shows, and says so when that one is gone', async () => {
    const asked: string[] = []
    server.use(http.delete('/api/v1/household', ({ request }) => {
      asked.push(new URL(request.url).search)
      return HttpResponse.json({ error: 'your household has changed; reload the page', code: 'HOUSEHOLD_CHANGED' }, { status: 409 })
    }))
    renderPage(<HouseholdSettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Delete household' }))
    expect(asked).toEqual([])
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Delete this household?' })).getByRole('button', { name: 'Delete household' }))
    expect(await screen.findByText(/your household has changed/)).toBeInTheDocument()
    await waitFor(() => expect(asked).toEqual(['?household_id=10']))
  })
})

describe('HouseholdSettingsPage account sharing table', () => {
  type Row = { account_id: number; name: string; account_type: string; currency: string; visibility: string }
  const accounts: Row[] = [
    { account_id: 11, name: 'Everyday Checking', account_type: 'checking', currency: 'USD', visibility: 'private' },
    { account_id: 12, name: 'Travel Card', account_type: 'credit_card', currency: 'USD', visibility: 'reports_only' },
    { account_id: 13, name: 'Brokerage', account_type: 'investment', currency: 'USD', visibility: 'full_read' },
    { account_id: 14, name: 'Rainy Day', account_type: 'savings', currency: 'USD', visibility: 'private' },
  ]
  let rows: Row[]

  beforeEach(() => {
    resetStores()
    setHouseholdScope(10)
    rows = accounts.map((row) => ({ ...row }))
  })

  function serveSaves(failIDs: number[] = []) {
    const puts: Array<{ id: number; body: { household_id: number; visibility: string } }> = []
    server.use(
      http.get('/api/v1/household/account-shares', () => HttpResponse.json({ data: rows, total: rows.length })),
      http.put('/api/v1/accounts/:id/shares', async ({ request, params }) => {
        const id = Number(params.id)
        const body = await request.json() as { household_id: number; visibility: string }
        puts.push({ id, body })
        if (failIDs.includes(id)) return HttpResponse.json({ error: 'offline' }, { status: 502 })
        return HttpResponse.json({ data: { id, account_id: id, household_id: body.household_id, visibility: body.visibility, created_at: '', updated_at: '' } })
      }),
    )
    return puts
  }

  it('lists only my accounts with their names and levels, and lets me change one row', async () => {
    const puts = serveSaves()
    renderPage(<HouseholdSettingsPage />)
    const table = await screen.findByRole('table', { name: 'Account sharing' })
    for (const row of rows) {
      const label = row.visibility === 'private' ? 'Not shared' : row.visibility === 'reports_only' ? 'In household reports' : 'Fully visible'
      expect(within(table).getByRole('button', { name: `Household visibility for ${row.name}: ${label}` })).toBeVisible()
      expect(within(table).getByText(row.name)).toBeVisible()
    }
    expect(within(table).getAllByRole('row')).toHaveLength(rows.length + 1)

    fireEvent.click(within(table).getByRole('button', { name: 'Household visibility for Everyday Checking: Not shared' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'In household reports' }))
    await waitFor(() => expect(within(table).getByRole('button', { name: 'Household visibility for Everyday Checking: In household reports' })).toBeVisible())
    expect(puts).toEqual([{ id: 11, body: { household_id: 10, visibility: 'reports_only' } }])

    // A failed save keeps the old level and says so.
    server.use(http.put('/api/v1/accounts/14/shares', () => HttpResponse.json({ error: 'offline' }, { status: 502 })))
    fireEvent.click(within(table).getByRole('button', { name: 'Household visibility for Rainy Day: Not shared' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Fully visible' }))
    expect(await within(table).findByRole('alert')).toHaveTextContent('Not saved. Try again.')
    expect(within(table).getByRole('button', { name: 'Household visibility for Rainy Day: Not shared' })).toBeVisible()
  })

  it('keeps the old level and asks to refresh when the server refuses a stale level', async () => {
    server.use(
      http.get('/api/v1/household/account-shares', () => HttpResponse.json({ data: rows, total: rows.length })),
      http.put('/api/v1/accounts/:id/shares', () => HttpResponse.json({
        error: 'invalid visibility; refresh the page and choose a sharing level again', code: 'INVALID_REQUEST',
      }, { status: 400 })),
    )
    renderPage(<HouseholdSettingsPage />)
    const table = await screen.findByRole('table', { name: 'Account sharing' })
    fireEvent.click(within(table).getByRole('button', { name: 'Household visibility for Everyday Checking: Not shared' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Fully visible' }))
    expect(await within(table).findByRole('alert')).toHaveTextContent('Sharing options changed. Refresh the page, then choose again.')
    expect(within(table).getByRole('button', { name: 'Household visibility for Everyday Checking: Not shared' })).toBeVisible()
  })

  it('sets every account to one level in one go, reports each row, and keeps a failed row at its old level', async () => {
    const puts = serveSaves([13])
    renderPage(<HouseholdSettingsPage />)
    const table = await screen.findByRole('table', { name: 'Account sharing' })
    fireEvent.change(screen.getByLabelText('Set all accounts to'), { target: { value: 'reports_only' } })
    fireEvent.click(screen.getByRole('button', { name: 'Apply to all accounts' }))

    expect(await screen.findByText('Set 2 of 3 accounts to In household reports. 1 failed and kept the previous level.')).toBeVisible()
    await waitFor(() => expect(within(table).getByRole('button', { name: 'Household visibility for Everyday Checking: In household reports' })).toBeVisible())
    expect(within(table).getByRole('button', { name: 'Household visibility for Rainy Day: In household reports' })).toBeVisible()
    // Brokerage already was not at the target: its failed save kept Fully visible and says why.
    expect(within(table).getByRole('button', { name: 'Household visibility for Brokerage: Fully visible' })).toBeVisible()
    expect(within(table).getByRole('alert')).toHaveTextContent('Not saved. Try again.')
    // Rows that already had the target are not sent again.
    expect(puts.map((p) => p.id).sort()).toEqual([11, 13, 14])
    expect(puts.every((p) => p.body.household_id === 10 && p.body.visibility === 'reports_only')).toBe(true)

    // Every row stays editable after the bulk action; the failed one succeeds on retry.
    server.use(http.put('/api/v1/accounts/13/shares', async ({ request }) => {
      const body = await request.json() as { household_id: number; visibility: string }
      puts.push({ id: 13, body })
      return HttpResponse.json({ data: { id: 1, account_id: 13, household_id: body.household_id, visibility: body.visibility, created_at: '', updated_at: '' } })
    }))
    fireEvent.click(within(table).getByRole('button', { name: 'Household visibility for Brokerage: Fully visible' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'In household reports' }))
    await waitFor(() => expect(within(table).getByRole('button', { name: 'Household visibility for Brokerage: In household reports' })).toBeVisible())
    expect(within(table).queryByRole('alert')).toBeNull()
    expect(puts.at(-1)).toEqual({ id: 13, body: { household_id: 10, visibility: 'reports_only' } })
  })

  it('shows a load failure with retry and an empty state when I have no accounts', async () => {
    let fail = true
    server.use(http.get('/api/v1/household/account-shares', () => fail
      ? HttpResponse.json({ error: 'offline' }, { status: 502 })
      : HttpResponse.json({ data: [], total: 0 })))
    renderPage(<HouseholdSettingsPage />)
    expect(await screen.findByText(/Couldn’t load your account sharing/)).toBeVisible()
    fail = false
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText(/You have no accounts yet/)).toBeVisible()
  })
})
