import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'

import { server } from '../test/server'
import { AccountIdentityPanel } from './AccountIdentityPanel'

const url = '*/api/v1/accounts/7/identity'
const saved = { holder_name: 'Jane Doe', account_number: '000123', routing_number: '', address: '' }

describe('AccountIdentityPanel', () => {
  it('reads the details only when opened and sends only what changed', async () => {
    let reads = 0
    let sent: unknown
    server.use(
      http.get(url, () => {
        reads++
        return HttpResponse.json({ data: saved })
      }),
      http.patch(url, async ({ request }) => {
        sent = await request.json()
        return HttpResponse.json({ data: { ...saved, account_number: '', address: 'Saved elsewhere' } })
      }),
    )
    render(<AccountIdentityPanel accountID={7} />)
    expect(reads).toBe(0)

    fireEvent.click(screen.getByRole('button', { name: /holder and account numbers/i }))
    const number = await screen.findByLabelText('Account number')
    expect(number).toHaveAttribute('type', 'password')
    fireEvent.click(screen.getByRole('button', { name: 'Reveal account number' }))
    expect(number).toHaveAttribute('type', 'text')

    fireEvent.change(number, { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save details' }))
    await waitFor(() => expect(sent).toBeDefined())
    expect(sent).toEqual({ account_number: '' })
    await waitFor(() => expect(screen.getByLabelText('Address')).toHaveValue('Saved elsewhere'))
    expect(reads).toBe(1)
  })

  it('offers nothing to save when the details could not be read', async () => {
    server.use(http.get(url, () => HttpResponse.json({ error: 'try again', code: 'INTERNAL' }, { status: 500 })))
    render(<AccountIdentityPanel accountID={7} />)
    fireEvent.click(screen.getByRole('button', { name: /holder and account numbers/i }))
    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Save details' })).not.toBeInTheDocument()
  })
})
