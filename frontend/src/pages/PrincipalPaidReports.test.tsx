import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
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
})
