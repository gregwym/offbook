import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { expect, it, vi } from 'vitest'
import { account1 } from '../test/fixtures'
import { server } from '../test/server'
import { CardStatement } from './CardStatement'

it('confirms a matching statement straight from its preview', async () => {
  const requests: unknown[] = []
  server.use(http.post('/api/v1/accounts/1/reconciliation/statement', async ({ request }) => {
    requests.push(await request.json())
    return HttpResponse.json({ data: { ledger: '-40', difference: '0', balance: { before: '-40', after: '-40' }, closing_day: [], version: 'v1' } })
  }))
  const onSaved = vi.fn()
  render(<CardStatement account={{ ...account1, id: 1, account_type: 'credit_card' }} checkpoints={[]} onSaved={onSaved} />)
  fireEvent.change(screen.getByLabelText('Closing date'), { target: { value: '2026-01-31' } })
  fireEvent.change(screen.getByLabelText(/Amount owed/), { target: { value: '40' } })
  fireEvent.click(screen.getByText('Preview statement'))
  fireEvent.click(await screen.findByText('Confirm statement'))
  await waitFor(() => expect(onSaved).toHaveBeenCalledOnce())
  expect(requests[1]).toEqual({ day: '2026-01-31', balance: '-40', excluded: [], save: true, version: 'v1' })
})
