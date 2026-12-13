import { fireEvent, render, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { server } from '../test/server'
import type { PlaidSourcePreview } from '../types/plaidSource'
import { PlaidSourceList } from './PlaidSourceList'

describe('PlaidSourceList', () => {
  it('keeps the date range, recovers a vanished last page and resets on filter changes', async () => {
    const calls: URLSearchParams[] = []
    let total = 101
    server.use(http.get('/api/v1/accounts/19/plaid-sources', ({ request }) => {
      const q = new URL(request.url).searchParams
      calls.push(q)
      const start = Number(q.get('offset'))
      const data = Array.from({ length: Math.min(25, total - start) }, (_, i) => ({
        id: start + i, outcome: 'booked', event: 'investment',
      }))
      return HttpResponse.json({ data, total })
    }))
    render(<form><PlaidSourceList accountID={19} /></form>)
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-05-01' } })
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-05-31' } })
    await screen.findByText('1–25 of 101')
    const field = screen.getByRole('spinbutton')
    expect(field.closest('form')?.checkValidity()).toBe(true)
    field.focus()
    for (const [value, range] of [['3', '51–75 of 101'], ['2', '26–50 of 101']]) {
      fireEvent.change(field, { target: { value } })
      fireEvent.keyDown(field, { key: 'Enter' })
      await screen.findByText(range)
      expect(field).toHaveFocus()
      expect(field).toHaveValue(null)
    }
    fireEvent.change(field, { target: { value: '5' } })
    fireEvent.click(screen.getByRole('button', { name: 'Go' }))
    await screen.findByText('101–101 of 101')
    expect(Object.fromEntries(calls.at(-1)!)).toMatchObject({
      offset: '100', limit: '25', from: '2026-05-01', to: '2026-05-31',
    })
    total = 32
    fireEvent.click(screen.getByRole('button', { name: 'Prev' }))
    await screen.findByText('26–32 of 32')
    total = 0
    fireEvent.click(screen.getByLabelText('Only unbooked'))
    await screen.findByText('No saved Plaid records match these filters.')
    expect(calls.at(-1)?.get('offset')).toBe('0')
    expect(screen.queryByRole('navigation')).not.toBeInTheDocument()
  })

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
