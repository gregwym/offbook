import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { resetStores } from '../test/testUtils'
import { SplitTransactionModal } from './SplitTransactionModal'

const tx = { ...fx.transaction1, amount: '-100.10' }

function setup() {
  const onSaved = vi.fn()
  const onClose = vi.fn()
  render(<SplitTransactionModal tx={tx} currency="USD" categories={fx.categories} onClose={onClose} onSaved={onSaved} />)
  return { onSaved, onClose }
}

const nested = [
  { ...fx.categoryGroceries, id: 10, name: 'Food', slug: 'food' },
  { ...fx.categoryGroceries, id: 11, name: 'Coffee', slug: 'coffee', parent_id: 10 },
  { ...fx.categoryGroceries, id: 20, name: 'Drinks', slug: 'drinks' },
  { ...fx.categoryGroceries, id: 21, name: 'Coffee', slug: 'drinks-coffee', parent_id: 20 },
]
const PETS = { ...fx.categoryGroceries, id: 77, name: 'Pets', slug: 'pets', is_system: false, user_id: 1, parent_id: null }
const categorizedTx = { ...tx, category_id: 10 }

describe('SplitTransactionModal (#438)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('blocks save until the parts sum exactly, then sends parent-signed amounts', async () => {
    let body: unknown
    server.use(
      http.put('/api/v1/transactions/:id/splits', async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ data: { ...tx, splits: [] } })
      }),
    )
    const { onSaved } = setup()
    const save = screen.getByRole('button', { name: 'Save split' })
    expect(save).toBeDisabled() // second part empty: not two valid parts yet
    expect(screen.getByRole('status')).toHaveTextContent('every part needs a non-zero amount')
    fireEvent.change(screen.getByLabelText('Amount for part 2'), { target: { value: '40.06' } })
    expect(screen.getByRole('status')).toHaveTextContent('Over-allocated by 40.06 USD.')
    expect(save).toBeDisabled()
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '60.05' } })
    expect(screen.getByRole('status')).toHaveTextContent('Over-allocated by 0.01 USD.')
    fireEvent.change(screen.getByLabelText('Amount for part 2'), { target: { value: '40.05' } })
    expect(screen.getByRole('status')).toHaveTextContent('Fully allocated.')
    expect(save).toBeEnabled()
    fireEvent.click(save)
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(body).toEqual({
      splits: [
        { category_id: tx.category_id ?? null, amount: '-60.05' },
        { category_id: null, amount: '-40.05' },
      ],
    })
  })

  it('takes more than 20 parts', () => {
    setup()
    const add = screen.getByRole('button', { name: /add (a )?(part|line|split)/i })
    for (let i = 0; i < 22; i++) fireEvent.click(add)
    expect(screen.getByLabelText('Amount for part 24')).toBeInTheDocument()
    expect(add).toBeEnabled()
  })

  it('shows the server error and stays open', async () => {
    server.use(
      http.put('/api/v1/transactions/:id/splits', () =>
        HttpResponse.json({ error: 'invalid splits: nope', code: 'INVALID_SPLITS' }, { status: 400 }),
      ),
    )
    const { onClose } = setup()
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '50.00' } })
    fireEvent.change(screen.getByLabelText('Amount for part 2'), { target: { value: '50.10' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save split' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('invalid splits: nope')
    expect(onClose).not.toHaveBeenCalled()
  })

  it('fills the last part with the remainder until the user edits it (#506)', () => {
    setup()
    const part2 = screen.getByLabelText('Amount for part 2') as HTMLInputElement
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '70.05' } })
    expect(part2.value).toBe('30.05')
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '70' } })
    expect(part2.value).toBe('30.10')
    expect(screen.getByRole('status')).toHaveTextContent('Fully allocated.')
    expect(screen.getByRole('button', { name: 'Save split' })).toBeEnabled()
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '120' } })
    expect(part2.value).toBe('') // over the total: nothing left to fill
    expect(screen.getByRole('status')).toHaveTextContent('Over-allocated by 19.90 USD.')
    fireEvent.change(part2, { target: { value: '5' } })
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '60' } })
    expect(part2.value).toBe('5') // user's own value is kept
    expect(screen.getByRole('status')).toHaveTextContent('35.10 USD left to allocate.')
  })

  it('does not rewrite a saved split on open or edit (#506)', () => {
    const saved = { ...tx, splits: [
      { id: 1, transaction_id: tx.id, category_id: 1, amount: '-60.05' },
      { id: 2, transaction_id: tx.id, category_id: 2, amount: '-40.05' },
    ] }
    render(<SplitTransactionModal tx={saved} currency="USD" categories={fx.categories} onClose={vi.fn()} onSaved={vi.fn()} />)
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '50' } })
    expect((screen.getByLabelText('Amount for part 2') as HTMLInputElement).value).toBe('40.05')
    expect(screen.getByRole('status')).toHaveTextContent('10.05 USD left to allocate.')
  })

  it('closes on Escape', () => {
    const { onClose } = setup()
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalled()
  })

  it('explains a stale split after the bank changed the amount (#445)', () => {
    const stale = { ...tx, amount: '-100.50', splits_need_attention: true, splits: [
      { id: 1, transaction_id: tx.id, category_id: 1, amount: '-60.05' },
      { id: 2, transaction_id: tx.id, category_id: 2, amount: '-40.05' },
    ] }
    render(<SplitTransactionModal tx={stale} currency="USD" categories={fx.categories} onClose={vi.fn()} onSaved={vi.fn()} />)
    expect(screen.getByRole('alert')).toHaveTextContent('bank changed this amount')
    expect(screen.getByRole('button', { name: 'Save split' })).toBeDisabled()
    expect(screen.getByRole('status')).toHaveTextContent('0.40 USD left to allocate.')
  })

  it('uses the nested searchable picker on one part and keeps the other line and remainder intact (#959)', async () => {
    const names: string[] = []
    server.use(http.put('/api/v1/transactions/:id/splits', async ({ request }) => {
      names.push(JSON.stringify(await request.json()))
      return HttpResponse.json({ data: { ...tx, splits: [] } })
    }))
    render(<MemoryRouter><SplitTransactionModal tx={categorizedTx} currency="USD" categories={nested} onClose={vi.fn()} onSaved={vi.fn()} /> </MemoryRouter>)
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '60' } })
    const part2 = screen.getByRole('button', { name: 'Category for part 2' })
    expect(screen.getByRole('button', { name: 'Category for part 1' })).toHaveTextContent('Food')
    fireEvent.click(part2)
    const options = within(screen.getByRole('listbox', { name: 'Category for part 2' })).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Uncategorized', 'Food', 'Coffee', 'Drinks', 'Coffee', '+ New category'])
    expect(options[2]).toHaveClass('pl-8')
    expect(options.at(-1)).toBe(screen.getByRole('option', { name: '+ New category' }))
    const search = screen.getByRole('combobox', { name: 'Search categories' })
    fireEvent.change(search, { target: { value: 'coffee' } })
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee', '+ New category'])
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(part2).toHaveTextContent('Drinks / Coffee')
    expect(part2).toHaveFocus()
    expect(screen.getByRole('button', { name: 'Category for part 1' })).toHaveTextContent('Food')
    expect(screen.getByLabelText('Amount for part 2')).toHaveValue('40.10')
    expect(screen.getByRole('status')).toHaveTextContent('Fully allocated.')
    expect(names).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', { name: 'Save split' }))
    await waitFor(() => expect(JSON.parse(names[0])).toEqual({
      splits: [
        { category_id: 10, amount: '-60' },
        { category_id: 21, amount: '-40.1' },
      ],
    }))
  })

  it('creates a category for the active part only, returns focus, and does not save the split until Save split (#959)', async () => {
    const created: unknown[] = []
    const saved: unknown[] = []
    server.use(
      http.post('/api/v1/categories', async ({ request }) => {
        const body = await request.json() as { name: string; parent_id?: number | null }
        created.push(body)
        return HttpResponse.json({ data: { ...PETS, name: body.name, parent_id: body.parent_id ?? null } }, { status: 201 })
      }),
      http.put('/api/v1/transactions/:id/splits', async ({ request }) => {
        saved.push(await request.json())
        return HttpResponse.json({ data: { ...tx, splits: [] } })
      }),
    )
    render(<MemoryRouter><SplitTransactionModal tx={categorizedTx} currency="USD" categories={nested} onClose={vi.fn()} onSaved={vi.fn()} /> </MemoryRouter>)
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '60' } })
    const part2 = screen.getByRole('button', { name: 'Category for part 2' })
    const openNew = (query: string) => {
      fireEvent.click(part2)
      fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: query } })
      fireEvent.click(screen.getByRole('option', { name: '+ New category' }))
    }
    openNew('Pet')
    let dlg = await screen.findByRole('dialog', { name: 'New category' })
    expect(within(dlg).getByLabelText('Name')).toHaveValue('Pet')
    fireEvent.click(within(dlg).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(part2).toHaveTextContent('Uncategorized')
    expect(part2).toHaveFocus()
    expect(screen.getByRole('dialog', { name: 'Split WHOLEFDS MKT' })).toBeInTheDocument()

    openNew('Pet')
    dlg = await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull())
    expect(created).toEqual([{ name: 'Pet', parent_id: null }])
    expect(part2).toHaveTextContent('Pet')
    // Focus returns in an effect that runs after the dialog leaves the page.
    await waitFor(() => expect(part2).toHaveFocus())
    expect(screen.getByRole('button', { name: 'Category for part 1' })).toHaveTextContent('Food')
    expect(screen.getByLabelText('Amount for part 2')).toHaveValue('40.10')
    expect(saved).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', { name: 'Save split' }))
    await waitFor(() => expect(saved).toEqual([{
      splits: [
        { category_id: 10, amount: '-60' },
        { category_id: PETS.id, amount: '-40.1' },
      ],
    }]))
  })

  it('keeps the draft when creating a category fails, and closes only the dialog on Escape (#959)', async () => {
    const saved: unknown[] = []
    server.use(
      http.post('/api/v1/categories', () => HttpResponse.json({ error: 'Could not create the category.', code: 'BROKEN' }, { status: 500 })),
      http.put('/api/v1/transactions/:id/splits', async ({ request }) => {
        saved.push(await request.json())
        return HttpResponse.json({ data: { ...tx, splits: [] } })
      }),
    )
    const onClose = vi.fn()
    render(<MemoryRouter><SplitTransactionModal tx={categorizedTx} currency="USD" categories={nested} onClose={onClose} onSaved={vi.fn()} /> </MemoryRouter>)
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '60' } })
    const part2 = screen.getByRole('button', { name: 'Category for part 2' })
    fireEvent.click(part2)
    const search = screen.getByRole('combobox', { name: 'Search categories' })
    fireEvent.keyDown(search, { key: 'Escape' })
    expect(screen.queryByRole('listbox', { name: 'Category for part 2' })).toBeNull()
    expect(part2).toHaveFocus()
    expect(onClose).not.toHaveBeenCalled()

    fireEvent.click(part2)
    fireEvent.click(screen.getByRole('option', { name: '+ New category' }))
    const dlg = await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.change(within(dlg).getByLabelText('Name'), { target: { value: 'Pet' } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    expect(await within(dlg).findByRole('alert')).toHaveTextContent('Could not create the category.')
    expect(part2).toHaveTextContent('Uncategorized')
    expect(screen.getByLabelText('Amount for part 1')).toHaveValue('60')
    expect(screen.getByLabelText('Amount for part 2')).toHaveValue('40.10')
    expect(saved).toHaveLength(0)
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(screen.getByRole('dialog', { name: 'Split WHOLEFDS MKT' })).toBeInTheDocument()
    expect(part2).toHaveFocus()
    expect(onClose).not.toHaveBeenCalled()
  })
})
