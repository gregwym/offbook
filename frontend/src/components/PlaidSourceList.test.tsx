import { fireEvent, render, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { server } from '../test/server'
import type { PlaidSourcePreview } from '../types/plaidSource'
import { PlaidSourceList } from './PlaidSourceList'

describe('PlaidSourceList', () => {
  it('previews the selected account and dates and distinguishes a missing balance anchor', async () => {
    const result = {
      sources: 2,
      changes: [{
        source_id: 71,
        before: { id: 23, amount: '-6', kind: 'flow', date: '2026-05-10', symbol: 'USD', pending: false },
        after: { id: 23, amount: '-7', kind: 'flow', date: '2026-05-10', symbol: 'USD', pending: false },
      }],
      balances: [
        { asset_id: 1, symbol: 'USD', date: '2026-05-10', before: '35', after: '34', difference: '-1' },
        { asset_id: 2, symbol: 'SIM', date: '2026-05-10', difference: '1' },
      ],
      excluded: [{ source_id: 72, reason: 'missing_amount' }],
    } satisfies PlaidSourcePreview
    server.use(
      http.get('/api/v1/accounts/19/plaid-sources', () => HttpResponse.json({ data: [], total: 0 })),
      http.get('/api/v1/accounts/19/plaid-sources/preview', ({ request }) => {
        expect(new URL(request.url).searchParams.toString()).toBe('from=2026-05-01&to=2026-05-31')
        return HttpResponse.json({ data: result })
      }),
    )

    render(<PlaidSourceList accountID={19} />)
    const preview = screen.getByRole('button', { name: 'Preview backfill' })
    expect(preview).toBeDisabled()
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-05-01' } })
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-05-31' } })
    fireEvent.click(preview)
    const balances = await screen.findByRole('table', { name: 'Projected account balances' })
    expect(within(balances).getByText('34')).toBeInTheDocument()
    expect(within(balances).getAllByText('Unknown')).toHaveLength(2)
    expect(within(balances).queryByText('-9')).not.toBeInTheDocument()
    expect(screen.getByRole('list', { name: 'Proposed ledger changes' })).toHaveTextContent('-7 USD')
    expect(screen.queryByRole('button', { name: /apply|save/i })).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-05-29' } })
    expect(screen.queryByRole('table', { name: 'Projected account balances' })).not.toBeInTheDocument()
  })
})
