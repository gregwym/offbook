import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { EditDetailsModal } from './EditDetailsModal'

const tx = { ...fx.transaction1, source: 'plaid' as const, merchant_name: 'SQ *BLUE BOTTLE', notes: null, tags: ['vacation'] }
const suggestions = [{ name: 'vacation', count: 2 }, { name: 'Work trip', count: 1 }]

function setup() {
  const onSaved = vi.fn()
  const onClose = vi.fn()
  render(<EditDetailsModal tx={tx} currency="USD" suggestions={suggestions} onClose={onClose} onSaved={onSaved} />)
  return { onSaved, onClose }
}

function capturePatch() {
  const bodies: unknown[] = []
  server.use(
    http.patch('/api/v1/transactions/:id', async ({ request }) => {
      bodies.push(await request.json())
      return HttpResponse.json({ data: tx })
    }),
  )
  return bodies
}

describe('EditDetailsModal (#569)', () => {
  it('shows the bank description and saves a fixed merchant and a note', async () => {
    const bodies = capturePatch()
    const { onSaved, onClose } = setup()
    expect(screen.getByRole('dialog', { name: 'Edit details' })).toBeInTheDocument()
    expect(screen.getByText('Bank description')).toBeInTheDocument()
    expect(screen.getByText('WHOLEFDS MKT')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Merchant'), { target: { value: '  Blue Bottle Coffee ' } })
    fireEvent.change(screen.getByLabelText('Notes'), { target: { value: 'Coffee with Sam' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(onClose).toHaveBeenCalled()
    expect(bodies).toEqual([{ merchant_name: 'Blue Bottle Coffee', notes: 'Coffee with Sam' }])
  })

  it('saving only a note leaves the bank merchant unpinned', async () => {
    const bodies = capturePatch()
    const { onSaved } = setup()
    fireEvent.change(screen.getByLabelText('Notes'), { target: { value: 'reimbursable' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(bodies).toEqual([{ notes: 'reimbursable' }])
  })

  it('clearing the merchant sends a blank so the bank name comes back', async () => {
    const bodies = capturePatch()
    const { onSaved } = setup()
    fireEvent.change(screen.getByLabelText('Merchant'), { target: { value: '   ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(bodies).toEqual([{ merchant_name: '' }])
  })

  it('closes without a request when nothing changed', () => {
    const bodies = capturePatch()
    const { onSaved, onClose } = setup()
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(onClose).toHaveBeenCalled()
    expect(onSaved).not.toHaveBeenCalled()
    expect(bodies).toEqual([])
  })

  it('keeps the dialog open with the server error when saving fails', async () => {
    server.use(
      http.patch('/api/v1/transactions/:id', () =>
        HttpResponse.json({ error: 'transaction not found', code: 'TRANSACTION_NOT_FOUND' }, { status: 404 }),
      ),
    )
    const { onSaved, onClose } = setup()
    fireEvent.change(screen.getByLabelText('Notes'), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('transaction not found')
    expect(onSaved).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('adds a suggested and a typed tag, removes one, and saves only the tags (#544)', async () => {
    const bodies = capturePatch()
    const { onSaved } = setup()
    expect(within(screen.getByRole('list', { name: 'Current tags' })).getByText('vacation')).toBeInTheDocument()
    // Tags it already has aren't suggested again.
    expect(screen.queryByRole('button', { name: 'Add tag vacation' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Add tag Work trip' }))
    fireEvent.click(screen.getByRole('button', { name: 'Remove tag vacation' }))
    // Typed but not added still counts on Save.
    fireEvent.change(screen.getByLabelText('New tag'), { target: { value: 'reimbursable' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(bodies).toEqual([{ tags: ['Work trip', 'reimbursable'] }])
  })

  it('shows the tag length limit without calling the server', () => {
    const bodies = capturePatch()
    setup()
    fireEvent.change(screen.getByLabelText('New tag'), { target: { value: 'x'.repeat(41) } })
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))
    expect(screen.getByRole('alert')).toHaveTextContent('40 characters')
    expect(bodies).toEqual([])
  })

  it('saves a filled total cost for a single-sided inflow', async () => {
    const bodies = capturePatch()
    const onSaved = vi.fn()
    render(<EditDetailsModal tx={tx} currency="USD" suggestions={suggestions} showTotalCost onClose={vi.fn()} onSaved={onSaved} />)
    fireEvent.change(screen.getByLabelText('Total cost'), { target: { value: '400' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(bodies).toEqual([{ total_cost: '400' }])
  })

  it('does not ask for the total cost in units of the holding', () => {
    render(<EditDetailsModal tx={tx} currency="BTC" suggestions={suggestions} showTotalCost onClose={vi.fn()} onSaved={vi.fn()} />)
    const input = screen.getByLabelText('Total cost')
    expect(input).toHaveAttribute('placeholder', 'What this batch cost in total')
    expect(input).toHaveAccessibleDescription(/in your primary currency/)
  })

  it('clears a filled total cost and rejects a negative one', async () => {
    const bodies = capturePatch()
    const onSaved = vi.fn()
    render(<EditDetailsModal tx={{ ...tx, total_cost: '400' }} currency="USD" suggestions={suggestions} showTotalCost onClose={vi.fn()} onSaved={onSaved} />)
    fireEvent.change(screen.getByLabelText('Total cost'), { target: { value: '-1' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Total cost must be a number zero or more.')
    expect(bodies).toEqual([])
    expect(onSaved).not.toHaveBeenCalled()
    fireEvent.change(screen.getByLabelText('Total cost'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(bodies).toEqual([{ clear_total_cost: true }])
  })
})
