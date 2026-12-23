import { fireEvent, render, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { server } from '../test/server'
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
})
