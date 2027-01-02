import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { renderPage, resetStores } from '../test/testUtils'
import { ReportsPage } from './ReportsPage'

beforeEach(() => {
  resetStores()
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 27, 12) })
})
afterEach(() => {
  vi.useRealTimers()
})

const fixedAssets = {
  key: 'fixed_assets',
  name: 'Fixed assets',
  amount: '45750',
  complete: true,
  shares: [
    { key: 'fixed_assets:asset:11', asset_id: 11, name: 'Home', amount: '30750', complete: true },
    { key: 'fixed_assets:asset:12', asset_id: 12, name: 'Car', amount: '15000', complete: true },
  ],
}

const row = (transaction_id: number, merchant: string, amount: string, extra: Record<string, unknown> = {}) => ({
  transaction_id, date: '2026-12-05', merchant, account_name: 'Everyday Checking', amount, categories: [], ...extra,
})

describe('Reports fixed asset payments', () => {
  it('opens Fixed assets into its assets and shows loan and direct payments for the parent and a share', async () => {
    const asked: URLSearchParams[] = []
    server.use(
      http.get('*/reports/options', () => HttpResponse.json({ data: fx.reportOptions })),
      http.get('*/reports/summary', () => HttpResponse.json({
        data: {
          ...fx.reportSummary, from: '2026-12-01', to: '2026-12-28',
          income: '60000', spending: '7600', net: '6650', trend: [],
          groups: [
            { key: 'category:901', name: 'Salary', income: '60000', spending: '0', income_complete: true, spending_complete: true },
            { key: 'category:902', name: 'Housing', income: '0', spending: '7600', income_complete: true, spending_complete: true },
          ],
          other_outflows: [fixedAssets],
        },
      })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        asked.push(query)
        const groupKey = query.get('group_key') ?? ''
        const rows = groupKey === 'fixed_assets:asset:11'
          ? [row(1, 'Mortgage payment', '750', { loan_part: 'receipt' }), row(2, 'Home deposit', '30000')]
          : groupKey === 'fixed_assets:asset:12'
            ? [row(3, 'Car deposit', '15000')]
            : [row(1, 'Mortgage payment', '750', { loan_part: 'receipt' }), row(2, 'Home deposit', '30000'), row(3, 'Car deposit', '15000')]
        const amount = groupKey === 'fixed_assets:asset:11' ? '30750' : groupKey === 'fixed_assets:asset:12' ? '15000' : '45750'
        return HttpResponse.json({
          from: '2026-12-01', to: '2026-12-28', direction: query.get('direction'), group_by: 'category', currency: 'USD',
          data: rows, total: rows.length, limit: 25, offset: 0, amount_total: amount,
        })
      }),
    )
    renderPage(<ReportsPage />, '/reports?tab=cash-flow')
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('Net+$6,650.00')
    const parentButton = await screen.findByRole('button', { name: 'Fixed assets $45,750.00, principal' })
    expect(parentButton).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByRole('button', { name: 'Home $30,750.00, principal' })).toBeNull()

    fireEvent.click(parentButton)
    expect(parentButton).toHaveAttribute('aria-expanded', 'true')
    expect(await screen.findByRole('button', { name: 'Home $30,750.00, principal' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Car $15,000.00, principal' })).toBeVisible()
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Fixed assets · $45,750.00')

    fireEvent.click(within(screen.getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const parent = await screen.findByRole('dialog', { name: 'Fixed assets' })
    expect(asked.at(-1)!.get('direction')).toBe('principal')
    expect(asked.at(-1)!.get('group_key')).toBe('fixed_assets')
    expect(await within(parent).findByText('Mortgage payment')).toBeVisible()
    expect(within(parent).getByText('Home deposit')).toBeVisible()
    expect(within(parent).getByText('Car deposit')).toBeVisible()
    expect(parent).toHaveTextContent('$45,750.00')
    fireEvent.click(within(parent).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(screen.getByRole('button', { name: 'Home $30,750.00, principal' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Home · $30,750.00')
    fireEvent.click(within(screen.getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const home = await screen.findByRole('dialog', { name: 'Home' })
    expect(asked.at(-1)!.get('group_key')).toBe('fixed_assets:asset:11')
    expect(await within(home).findByText('Mortgage payment')).toBeVisible()
    expect(within(home).getByText('Home deposit')).toBeVisible()
    expect(home).toHaveTextContent('$30,750.00')
    fireEvent.click(within(home).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(parentButton)
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Home $30,750.00, principal' })).toBeNull())
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Fixed assets · $45,750.00')
  })
})
