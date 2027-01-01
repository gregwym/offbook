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

const fixedAssets = { key: 'fixed_assets', name: 'Fixed assets', amount: '750', complete: true }

describe('Reports principal paid', () => {
  it('shows Principal paid beside zero spending when loan rows net to principal only', async () => {
    server.use(
      http.get('*/reports/options', () => HttpResponse.json({ data: fx.reportOptions })),
      http.get('*/reports/summary', () => HttpResponse.json({
        data: {
          ...fx.reportSummary, from: '2026-12-01', to: '2026-12-28',
          income: '0', spending: '0', net: '0', groups: [], trend: [],
          principal_paid: '750', principal_paid_complete: true,
        },
      })),
    )
    renderPage(<ReportsPage />, '/reports?tab=spending')
    expect(await screen.findByRole('button', { name: /Principal paid/ })).toHaveTextContent('$750.00')
    await waitFor(() => expect(screen.queryByText('No matching spending')).toBeNull())
  })

  it('takes fixed assets off Net, draws them as its own branch and lists what is behind both', async () => {
    const asked: URLSearchParams[] = []
    server.use(
      http.get('*/reports/options', () => HttpResponse.json({ data: fx.reportOptions })),
      http.get('*/reports/summary', () => HttpResponse.json({
        data: {
          ...fx.reportSummary, from: '2026-12-01', to: '2026-12-28',
          income: '5000', spending: '2600', net: '1650', trend: [],
          groups: [
            { key: 'category:901', name: 'Salary', income: '5000', spending: '0', income_complete: true, spending_complete: true },
            { key: 'category:902', name: 'Housing', income: '0', spending: '2600', income_complete: true, spending_complete: true },
          ],
          principal_paid: '750', principal_paid_complete: true,
          other_outflows: [fixedAssets],
        },
      })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        asked.push(query)
        const net = query.get('direction') === 'net'
        return HttpResponse.json({
          from: '2026-12-01', to: '2026-12-28', direction: query.get('direction'), group_by: 'category', currency: 'USD',
          data: [], total: 0, limit: 25, offset: 0, amount_total: net ? '1650' : '750', ...(net ? { other_outflows: [fixedAssets] } : {}),
        })
      }),
    )
    renderPage(<ReportsPage />, '/reports?tab=cash-flow')
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('Net+$1,650.00')
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Savings rate48.0%')
    const details = screen.getByLabelText('Selection details')

    fireEvent.click(screen.getByRole('button', { name: 'Fixed assets $750.00, principal' }))
    expect(details).toHaveTextContent('Fixed assets · $750.00')
    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))
    const principal = await screen.findByRole('dialog', { name: 'Fixed assets' })
    expect(asked.at(-1)!.get('direction')).toBe('principal')
    expect(asked.at(-1)!.get('group_key')).toBe('fixed_assets')
    fireEvent.click(within(principal).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(screen.getByRole('button', { name: 'Net left $1,650.00, net' }))
    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))
    const net = await screen.findByRole('dialog', { name: 'Net left' })
    expect(await within(net).findByText('Fixed assets')).toBeVisible()
    expect(net).toHaveTextContent('−$750.00')
    expect(net).toHaveTextContent('+$1,650.00')
  })
})
