import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import { TransactionsPage } from '../pages/TransactionsPage'

const API = '/api/v1'
const PETS = { ...fx.categoryGroceries, id: 77, name: 'Pets', slug: 'pets', is_system: false, user_id: 1 }
const FOOD = { ...fx.categoryGroceries, id: 10, name: 'Food', slug: 'food', is_system: false, user_id: 1, parent_id: null }

// #581/#959: the shared nested picker offers "+ New category" at the end; the
// dialog creates the category and only the originating row is selected.
describe('New category from the transaction row picker (#581)', () => {
  beforeEach(() => {
    resetStores()
  })

  function install(failCreate = false) {
    const created: unknown[] = []
    const patched: unknown[] = []
    const row = { ...fx.transaction1, id: 91, description: 'VET CLINIC 22', merchant_name: null, description_clean: null, category_id: null }
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...fx.categories, FOOD], total: 3 })),
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })),
      http.post(`${API}/categories`, async ({ request }) => {
        const body = (await request.json()) as { name: string; parent_id?: number | null }
        created.push(body)
        if (failCreate) {
          return HttpResponse.json({ error: 'Cannot create right now.', code: 'CATEGORY_CREATE_FAILED' }, { status: 500 })
        }
        if (body.name === 'Groceries') {
          return HttpResponse.json({ error: 'name taken', code: 'CATEGORY_NAME_TAKEN' }, { status: 409 })
        }
        return HttpResponse.json({ data: { ...PETS, name: body.name, parent_id: body.parent_id ?? null } }, { status: 201 })
      }),
      http.patch(`${API}/transactions/91`, async ({ request }) => {
        patched.push(await request.json())
        return HttpResponse.json({ data: { ...row, category_id: PETS.id, categorization_method: 'manual' } })
      }),
    )
    return { created, patched }
  }

  async function pickNew(query = '') {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    const trigger = screen.getAllByRole('button', { name: 'Category for VET CLINIC 22' })[0]
    fireEvent.click(trigger)
    if (query) fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: query } })
    fireEvent.click(screen.getByRole('option', { name: '+ New category' }))
    return trigger
  }

  it('creates the category and categorises only the originating row with it', async () => {
    const { created, patched } = install()
    const trigger = await pickNew()
    const dlg = await screen.findByRole('dialog', { name: 'New category' })
    expect(trigger).toHaveTextContent('Uncategorized')
    expect(within(dlg).getByLabelText('Name')).toHaveFocus()
    expect(within(dlg).getByRole('link', { name: 'Manage categories' })).toHaveAttribute('href', '/settings/categories')
    expect(within(dlg).getByLabelText('Name')).toHaveValue('')

    // Duplicate name: a sentence in the dialog, nothing sent to the row.
    fireEvent.change(within(dlg).getByLabelText('Name'), { target: { value: 'Groceries' } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    expect(await within(dlg).findByRole('alert')).toHaveTextContent('“Groceries” already exists. Pick a different name.')
    expect(patched).toHaveLength(0)

    fireEvent.change(within(dlg).getByLabelText('Name'), { target: { value: 'Pets' } })
    fireEvent.change(within(dlg).getByLabelText('Group under (optional)'), { target: { value: String(FOOD.id) } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(patched).toEqual([{ category_id: PETS.id }]))
    expect(created).toEqual([
      { name: 'Groceries', parent_id: null },
      { name: 'Pets', parent_id: FOOD.id },
    ])
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Category for VET CLINIC 22' })[0]).toHaveAttribute('title', 'Food / Pets'))
    expect(trigger).toHaveFocus()
  })

  it('carries a search term into the dialog; cancel and Escape send nothing and keep the previous value', async () => {
    const { created, patched } = install()
    const trigger = await pickNew('Pet')
    const dlg = await screen.findByRole('dialog', { name: 'New category' })
    expect(within(dlg).getByLabelText('Name')).toHaveValue('Pet')
    fireEvent.click(within(dlg).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(trigger).toHaveFocus()
    expect(trigger).toHaveTextContent('Uncategorized')

    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('option', { name: '+ New category' }))
    await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(trigger).toHaveTextContent('Uncategorized')
    expect(trigger).toHaveFocus()
    expect(created).toHaveLength(0)
    expect(patched).toHaveLength(0)
  })

  it('keeps the dialog, row value and focus usable when category creation fails', async () => {
    const { created, patched } = install(true)
    const trigger = await pickNew('Pet care')
    const dlg = await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    expect(await within(dlg).findByRole('alert')).toHaveTextContent('Cannot create right now.')
    expect(within(dlg).getByLabelText('Name')).toHaveValue('Pet care')
    expect(trigger).toHaveTextContent('Uncategorized')
    expect(created).toHaveLength(1)
    expect(patched).toHaveLength(0)
    fireEvent.click(within(dlg).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(trigger).toHaveFocus()
    expect(trigger).toHaveTextContent('Uncategorized')
  })
})
