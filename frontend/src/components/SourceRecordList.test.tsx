import { fireEvent, render, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { server } from '../test/server'
import type { SourceRecord } from '../types/sourceRecord'
import { SourceRecordList } from './SourceRecordList'

describe('SourceRecordList', () => {
  it('keeps the date range, recovers a vanished last page and resets on filter changes', async () => {
    const calls: URLSearchParams[] = []
    let total = 101
    server.use(http.get('/api/v1/accounts/19/source-records', ({ request }) => {
      const q = new URL(request.url).searchParams
      calls.push(q)
      const start = Number(q.get('offset'))
      const data = Array.from({ length: Math.min(25, total - start) }, (_, i) => ({
        id: start + i, source: 'plaid', current: true, outcome: 'booked', event: 'investment',
      }))
      return HttpResponse.json({ data, total })
    }))
    render(<form><SourceRecordList accountID={19} /></form>)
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
    await screen.findByText('No sources match these filters.')
    expect(calls.at(-1)?.get('offset')).toBe('0')
    expect(screen.queryByRole('navigation')).not.toBeInTheDocument()
  })

  it('says why a line that repeats another one is skipped', async () => {
    server.use(http.get('/api/v1/accounts/5/source-records', () => HttpResponse.json({
      data: [{
        id: 83, source: 'ai', source_key: 'fixture-repeat', origin: 'plan.pdf', description: 'Sold AG-1', current: true, line: 9,
        booked_date: '2026-05-11', outcome: 'skipped', reason: 'repeated_line',
      } satisfies SourceRecord], total: 1,
    })))
    render(<SourceRecordList accountID={5} />)
    expect(await screen.findByText('Another line of the same file tells the same event.')).toBeInTheDocument()
    expect(screen.getByText('Skipped')).toBeInTheDocument()
  })

  it('lists every source of a transaction and opens the exact original', async () => {
    const selected = {
      id: 81, source: 'plaid', source_key: 'fixture', origin: 'Example Bank', current: true, event: 'added', booked_date: '2026-05-11',
      first_seen_at: '2026-05-11T10:00:00Z', last_seen_at: '2026-05-12T10:00:00Z',
      outcome: 'booked', transaction_id: 17,
    } satisfies SourceRecord
    const line = {
      id: 82, source: 'csv', source_key: 'fixture-line', origin: 'statement.csv', description: 'COFFEE', current: true, line: 4,
      booked_date: '2026-05-11', outcome: 'linked', transaction_id: 17,
    } satisfies SourceRecord
    const raw = '{"amount":0.123456789012345678,"new_field":"synthetic"}'
    const requests: string[] = []
    server.use(
      http.get('/api/v1/accounts/:id/source-records', ({ request, params }) => {
        requests.push(new URL(request.url).searchParams.get('transaction_id') ?? '')
        expect(params.id).toBe('5')
        return HttpResponse.json({ data: [selected, line], total: 2 })
      }),
      http.get('/api/v1/accounts/:id/source-records/81', () => HttpResponse.json({
        data: { ...selected, payload: raw,
          supplemental_description: { text: 'ORIGINAL BANK MEMO', received_at: '2026-06-03T07:00:00Z' },
          entries: [{ id: 22, symbol: 'USD', amount: '-7', date: '2026-05-11', kind: 'flow', deleted: false }] },
      })),
    )
    render(<SourceRecordList accountID={5} transactionID={17} />)
    fireEvent.click(await screen.findByRole('button', { name: /Example Bank.*Booked/ }))
    expect(screen.getByRole('button', { name: /statement.csv.*Same as your entry/ })).toBeInTheDocument()
    expect((await screen.findByLabelText('Original record')).textContent).toBe(raw)
    expect(screen.getByText('ORIGINAL BANK MEMO')).toBeInTheDocument()
    expect(screen.getByText(/Bank description received later/).querySelector('time')).toHaveAttribute('datetime', '2026-06-03T07:00:00Z')
    expect(screen.getByRole('list', { name: 'Associated ledger entries' })).toBeInTheDocument()
    expect(requests).toEqual(['17'])
  })
})
