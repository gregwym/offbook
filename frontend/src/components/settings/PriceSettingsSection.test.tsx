import { beforeEach, expect, it } from 'vitest'
import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { Route, Routes } from 'react-router-dom'
import { server } from '../../test/server'
import * as fx from '../../test/fixtures'
import { renderPage, resetStores, signInAs } from '../../test/testUtils'
import { AccountsPage } from '../../pages/AccountsPage'
import { InsightsPage } from '../../pages/InsightsPage'
import { InvestmentsPage } from '../../pages/InvestmentsPage'
import { SettingsPage } from '../../pages/SettingsPage'
import type { Portfolio } from '../../types/portfolio'
import { PriceSettingsSection } from './PriceSettingsSection'
import { resetPriceRefresh } from './priceRefresh'

beforeEach(() => {
  resetStores()
  resetPriceRefresh()
})

const item = (data: unknown) => HttpResponse.json({ data })
const serverSettings = (canManage: boolean, auto: boolean) =>
  item({ can_manage: canManage, auto_price_refresh: auto, signup_mode: 'invite_only' })

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((yes) => { resolve = yes })
  return { promise, resolve }
}

const settingsAt = (section: string) => renderPage(
  <Routes><Route path="/settings/:section?" element={<SettingsPage />} /></Routes>, `/settings/${section}`)

const card = async (name: string) => (await screen.findByRole('heading', { name })).closest('section') as HTMLElement

it('refreshes prices from Market prices, shows progress, and names what changed', async () => {
  const gate = deferred<{ refreshed: number; historical: number; history_incomplete: boolean; skipped: string[] }>()
  let calls = 0
  server.use(
    http.get('*/server/settings', () => serverSettings(true, true)),
    http.post('*/prices/refresh', async () => {
      calls++
      return item({ ...(await gate.promise), as_of: '2027-01-01' })
    }),
  )
  renderPage(<PriceSettingsSection />)
  const button = await screen.findByRole('button', { name: 'Refresh prices now' })
  fireEvent.click(button)
  expect(await screen.findByText('Refreshing prices…')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Refresh prices now' })).toBeDisabled()
  expect(calls).toBe(1)

  gate.resolve({ refreshed: 2, historical: 15, history_incomplete: true, skipped: ['GRT'] })
  const note = await screen.findByText(/15 historical prices added/)
  expect(note).toHaveTextContent('2 prices refreshed')
  expect(note).toHaveTextContent('not updated: GRT')
  expect(note).toHaveTextContent('Refresh again to retry')
  expect(screen.queryByText('Refreshing prices…')).toBeNull()
  expect(screen.getByRole('button', { name: 'Refresh prices now' })).toBeEnabled()

  fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
  expect(screen.queryByText(/historical prices added/)).toBeNull()
})

it('lets a person who is not an administrator refresh prices while automatic updates stay read-only', async () => {
  let calls = 0
  server.use(
    http.get('*/server/settings', () => serverSettings(false, false)),
    http.post('*/prices/refresh', () => {
      calls++
      return item({ refreshed: 1, historical: 0, history_incomplete: false, skipped: [], as_of: '2027-01-01' })
    }),
  )
  renderPage(<PriceSettingsSection />)
  expect(await screen.findByText('Daily price updates are off.')).toBeVisible()
  expect(screen.queryByRole('checkbox')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Refresh prices now' }))
  const note = await screen.findByText(/1 price refreshed/)
  expect(note).toHaveTextContent('1 price refreshed')
  expect(calls).toBe(1)
})

it('shows a failed refresh and lets the next try succeed, clearing the error', async () => {
  let calls = 0
  server.use(
    http.get('*/server/settings', () => serverSettings(true, false)),
    http.post('*/prices/refresh', () => {
      calls++
      if (calls === 1) return HttpResponse.json({ error: 'Price providers did not answer' }, { status: 502 })
      return item({ refreshed: 3, historical: 2, history_incomplete: false, skipped: ['ONE'], as_of: '2027-01-01' })
    }),
  )
  renderPage(<PriceSettingsSection />)
  fireEvent.click(await screen.findByRole('button', { name: 'Refresh prices now' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Price providers did not answer')

  fireEvent.click(screen.getByRole('button', { name: 'Refresh prices now' }))
  const note = await screen.findByText(/2 historical prices added/)
  expect(note).toHaveTextContent('3 prices refreshed')
  expect(note).toHaveTextContent('not updated: ONE')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(calls).toBe(2)
})

it('keeps a running refresh going across leaving and returning, without a second request or an error', async () => {
  const gate = deferred<{ refreshed: number; historical: number; history_incomplete: boolean; skipped: string[] }>()
  let calls = 0
  server.use(
    http.get('*/server/settings', () => serverSettings(true, true)),
    http.post('*/prices/refresh', async () => {
      calls++
      return item({ ...(await gate.promise), as_of: '2027-01-01' })
    }),
  )
  const first = settingsAt('prices')
  fireEvent.click(await screen.findByRole('button', { name: 'Refresh prices now' }))
  expect(await screen.findByText('Refreshing prices…')).toBeVisible()
  expect(calls).toBe(1)
  first.unmount()

  settingsAt('prices')
  expect(await screen.findByText('Refreshing prices…')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Refresh prices now' })).toBeDisabled()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(calls).toBe(1)

  gate.resolve({ refreshed: 2, historical: 0, history_incomplete: false, skipped: [] })
  expect(await screen.findByText(/2 prices refreshed/)).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(calls).toBe(1)
})

it('clears a shown result or error when another user signs in', async () => {
  let calls = 0
  server.use(
    http.get('*/server/settings', () => serverSettings(true, true)),
    http.post('*/prices/refresh', () => {
      calls++
      if (calls === 2) return HttpResponse.json({ error: 'Not for the next person' }, { status: 502 })
      return item({ refreshed: 1, historical: 0, history_incomplete: false, skipped: ['ONLY-A'], as_of: '2027-01-01' })
    }),
  )
  renderPage(<PriceSettingsSection />)
  fireEvent.click(await screen.findByRole('button', { name: 'Refresh prices now' }))
  expect(await screen.findByText(/not updated: ONLY-A/)).toBeVisible()

  signInAs(2)
  await waitFor(() => expect(screen.queryByText(/ONLY-A/)).toBeNull())
  expect(screen.queryByRole('status')).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Refresh prices now' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Not for the next person')
  signInAs(3)
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
})

it('drops an in-flight refresh when another user signs in, so their click starts their own', async () => {
  const first = deferred<{ refreshed: number; historical: number; history_incomplete: boolean; skipped: string[] }>()
  const second = deferred<{ refreshed: number; historical: number; history_incomplete: boolean; skipped: string[] }>()
  let calls = 0
  server.use(
    http.get('*/server/settings', () => serverSettings(true, true)),
    http.post('*/prices/refresh', async () => {
      calls++
      return item({ ...(await (calls === 1 ? first.promise : second.promise)), as_of: '2027-01-01' })
    }),
  )
  renderPage(<PriceSettingsSection />)
  fireEvent.click(await screen.findByRole('button', { name: 'Refresh prices now' }))
  expect(await screen.findByText('Refreshing prices…')).toBeVisible()
  expect(calls).toBe(1)

  signInAs(2)
  await waitFor(() => expect(screen.queryByText('Refreshing prices…')).toBeNull())
  expect(screen.getByRole('button', { name: 'Refresh prices now' })).toBeEnabled()

  fireEvent.click(screen.getByRole('button', { name: 'Refresh prices now' }))
  expect(await screen.findByText('Refreshing prices…')).toBeVisible()
  expect(calls).toBe(2)

  await act(async () => {
    first.resolve({ refreshed: 1, historical: 0, history_incomplete: false, skipped: ['ONLY-A'] })
    await first.promise
  })
  expect(screen.queryByText(/ONLY-A/)).toBeNull()
  expect(screen.getByText('Refreshing prices…')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Refresh prices now' })).toBeDisabled()

  second.resolve({ refreshed: 1, historical: 0, history_incomplete: false, skipped: ['ONLY-B'] })
  expect(await screen.findByText(/not updated: ONLY-B/)).toBeVisible()
  expect(screen.queryByText(/ONLY-A/)).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

it('shows the new prices on Insights, Investments and Accounts after a refresh without a reload', async () => {
  let refreshed = false
  const portfolio = (value: string): Portfolio => ({
    from: '2026-01-01', to: '2026-01-31', current: true, currency: 'USD', interval: 'month',
    joined: [], accounts: [{
      account_id: 1, name: 'Broker', account_type: 'investment', owner_user_id: 1, visibility: 'full_read',
      selected: true, value, complete: true, records_from: '2025-04-01', starts_with_balance: true, start: '100', end: value,
    }],
    gain: { total: '20', market: '18', dividends: '2', interest: '0', rewards: '0', fees: '0' },
    complete: true, start: '100', end: value, return: '0.20',
    net_deposits: { total: '50', deposits: '50', withdrawals: '0', other: '0' },
    points: [{ date: '2026-01-31', value, net_deposits: '50', gain: '20', return: '0.20', complete: true }],
    holdings: [{
      symbol: 'ACME', asset_id: 10, kind: 'fund', name: 'Example fund', quantity: '2', price: value, value, cost: '120',
      price_as_of: null, unconfirmed: false, start: '100', net_invested: '50',
      gain: { total: '20', market: '18', dividends: '2', interest: '0', rewards: '0', fees: '0' },
      trend: [], accounts: [{ account_id: 1, quantity: '2', value, cost: '120' }],
    }],
    income: [{ from: '2026-01-01', to: '2026-02-01', dividends: '2', interest: '0', rewards: '0' }],
    unpriced: [], oldest_price: null, activity: [], activity_count: 0,
  })
  server.use(
    http.get('*/server/settings', () => serverSettings(true, true)),
    http.post('*/prices/refresh', () => {
      refreshed = true
      return item({ refreshed: 2, historical: 0, history_incomplete: false, skipped: [], as_of: '2027-01-01' })
    }),
    http.get('*/dashboard/summary', () => item({ ...fx.dashboardSummary, net_worth: refreshed ? '2000' : '1000' })),
    http.get('*/api/v1/accounts', () => item([{ ...fx.account1, balance: refreshed ? '2000' : '1234.56' }])),
    http.get('*/dashboard/portfolio', () => item(portfolio(refreshed ? '180' : '170'))),
    http.get('*/dashboard/portfolio/activity', () => HttpResponse.json({ data: [], total: 0 })),
  )

  renderPage(<InsightsPage />)
  const netBefore = await card('Net worth')
  await waitFor(() => expect(netBefore).toHaveTextContent('$1,000.00'))
  cleanup()

  renderPage(<AccountsPage />)
  expect(await screen.findByLabelText('Cash total')).toHaveTextContent('$1,234.56')
  cleanup()

  renderPage(<InvestmentsPage />, '/investments')
  const before = within(await screen.findByRole('region', { name: 'Holdings' }))
  expect((await before.findByRole('button', { name: /ACME/ })).textContent).toContain('$170.00')
  cleanup()

  settingsAt('prices')
  fireEvent.click(await screen.findByRole('button', { name: 'Refresh prices now' }))
  expect(await screen.findByText(/2 prices refreshed/)).toBeVisible()
  cleanup()

  renderPage(<InsightsPage />)
  const netAfter = await card('Net worth')
  await waitFor(() => expect(netAfter).toHaveTextContent('$2,000.00'))
  cleanup()

  renderPage(<AccountsPage />)
  expect(await screen.findByLabelText('Cash total')).toHaveTextContent('$2,000.00')
  cleanup()

  renderPage(<InvestmentsPage />, '/investments')
  const after = within(await screen.findByRole('region', { name: 'Holdings' }))
  expect((await after.findByRole('button', { name: /ACME/ })).textContent).toContain('$180.00')
})
