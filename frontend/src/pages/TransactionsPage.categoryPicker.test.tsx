import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { TransactionsPage } from './TransactionsPage'

const API = '/api/v1'
const FOOD = { ...fx.categoryGroceries, id: 10, name: 'Food', slug: 'food', parent_id: null }
const FOOD_COFFEE = { ...fx.categoryGroceries, id: 11, name: 'Coffee', slug: 'food-coffee', parent_id: 10 }
const DRINKS = { ...fx.categoryGroceries, id: 20, name: 'Drinks', slug: 'drinks', parent_id: null }
const DRINKS_COFFEE = { ...fx.categoryGroceries, id: 21, name: 'Coffee', slug: 'drinks-coffee', parent_id: 20 }
const TRAVEL = { ...fx.categoryGroceries, id: 30, name: 'Travel', slug: 'travel', parent_id: null }
const RECONCILIATION = { ...fx.categoryGroceries, id: 40, name: 'Reconciliation', slug: 'reconciliation', parent_id: null }
const PETS = { ...fx.categoryGroceries, id: 77, name: 'Pets', slug: 'pets', is_system: false, user_id: 1, parent_id: null }
const nested = [FOOD, FOOD_COFFEE, DRINKS, DRINKS_COFFEE, TRAVEL]

function startSelecting() {
  fireEvent.click(screen.getByRole('button', { name: 'Select', }))
}

function optionsFor(name: string) {
  return within(screen.getByRole('listbox', { name })).getAllByRole('option')
}

function pickOption(name: string, option: string) {
  fireEvent.click(within(screen.getByRole('listbox', { name })).getByRole('option', { name: option }))
}

function row(id: number, description: string, extra: Record<string, unknown> = {}) {
  return {
    ...fx.transaction1, id, description, description_clean: description, merchant_name: null,
    category_id: null as number | null, categorization_method: null as string | null, ...extra,
  }
}

function categoryList(cats = nested) {
  return http.get(`${API}/categories`, () => HttpResponse.json({ data: cats, total: cats.length }))
}

function installRow(extra: Record<string, unknown> = {}, failCreate = false) {
  const created: unknown[] = []
  const patched: unknown[] = []
  const rowState = row(91, 'VET CLINIC 22', extra)
  server.use(
    categoryList(),
    http.get(`${API}/transactions`, () => HttpResponse.json({ data: [rowState], total: 1 })),
    http.post(`${API}/categories`, async ({ request }) => {
      const body = await request.json() as { name: string; parent_id?: number | null }
      created.push(body)
      if (failCreate) return HttpResponse.json({ error: 'Could not create the category.', code: 'BROKEN' }, { status: 500 })
      return HttpResponse.json({ data: { ...PETS, name: body.name, parent_id: body.parent_id ?? null } }, { status: 201 })
    }),
    http.patch(`${API}/transactions/91`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      patched.push(body)
      if ('clear_category' in body) { rowState.category_id = null; rowState.categorization_method = null } else {
        rowState.category_id = body.category_id as number
        rowState.categorization_method = 'manual'
      }
      return HttpResponse.json({ data: rowState })
    }),
  )
  return { created, patched, rowState }
}

describe('TransactionsPage nested category picker (#959)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('refreshes the row and filter pickers when the page returns to the foreground', async () => {
    let current = [FOOD, FOOD_COFFEE, DRINKS, DRINKS_COFFEE, TRAVEL]
    installRow()
    server.use(http.get(`${API}/categories`, () => HttpResponse.json({ data: current, total: current.length })))
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    const trigger = screen.getAllByRole('button', { name: 'Category for VET CLINIC 22' })[0]
    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'drinks / coffee' } })
    pickOption('Category for VET CLINIC 22', 'Drinks / Coffee')
    await waitFor(() => expect(trigger).toHaveAttribute('title', 'Drinks / Coffee'))

    // Another session renames Drinks, restyles its child, and adds a child
    // under it; the page stays open and just comes back to the foreground.
    current = [
      { ...DRINKS, name: 'Beverages', icon: 'car', color: '#10B981' },
      { ...DRINKS_COFFEE, name: 'Latte', icon: 'landmark', color: '#3B82F6' },
      { ...TRAVEL, parent_id: DRINKS.id, icon: 'plane', color: '#8B5CF6' },
    ]
    window.dispatchEvent(new Event('focus'))
    await waitFor(() => expect(trigger).toHaveAttribute('title', 'Beverages / Latte'))
    expect(trigger).toHaveTextContent('Latte')

    fireEvent.click(trigger)
    let options = optionsFor('Category for VET CLINIC 22')
    expect(options.map((o) => o.textContent)).toEqual(['Uncategorized', 'Beverages', 'Latte', 'Travel', '+ New category'])
    expect(options[2]).toHaveClass('pl-8')
    expect(options[2].querySelector('.lucide-landmark')).not.toBeNull()
    expect(options[2].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#3B82F6')
    expect(options[3]).toHaveClass('pl-8')
    expect(options[3].querySelector('.lucide-plane')).not.toBeNull()
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search categories' }), { key: 'Escape' })

    fireEvent.click(screen.getByRole('button', { name: 'Filters' }))
    const dialog = screen.getByRole('dialog', { name: 'Filters' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Category' }))
    options = optionsFor('Category')
    expect(options.map((o) => o.textContent)).toEqual(['All', 'Uncategorized', 'Beverages', 'Latte', 'Travel'])
    expect(options[3]).toHaveClass('pl-8')
    expect(options[3].querySelector('.lucide-landmark')).not.toBeNull()
  })

  it('shows compact category icons in the bulk actions picker', async () => {
    const styled = [
      { ...FOOD, icon: 'utensils', color: '#F59E0B' },
      { ...FOOD_COFFEE, icon: 'landmark', color: '#3B82F6' },
      { ...DRINKS, icon: 'car', color: '#10B981' },
      TRAVEL,
    ]
    installRow()
    server.use(categoryList(styled))
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    startSelecting()
    fireEvent.click(screen.getByLabelText(/select all \d+ selectable transactions on this page/i))
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    const trigger = within(bar).getByRole('button', { name: 'Set category for selected' })
    expect(trigger).toHaveClass('min-h-9')
    fireEvent.click(trigger)
    const options = optionsFor('Set category for selected')
    expect(options.map((o) => o.textContent)).toEqual(['Uncategorized', 'Food', 'Coffee', 'Drinks', 'Travel', '+ New category'])
    expect(options[2]).toHaveClass('pl-8')
    expect(options[2].querySelector('.lucide-landmark')).not.toBeNull()
    expect(options[2].querySelector('svg')).toHaveAttribute('width', '10')
    expect(options[2].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#3B82F6')
  })

  it('filters by a nested, searchable picker with All and Uncategorized and real category icons', async () => {
    const styled = [
      { ...FOOD, icon: 'utensils', color: '#F59E0B' },
      { ...FOOD_COFFEE, icon: 'landmark', color: '#3B82F6' },
      { ...DRINKS, icon: 'car', color: '#10B981' },
      { ...DRINKS_COFFEE, icon: 'gift', color: '#EC4899' },
      TRAVEL,
    ]
    installRow()
    server.use(categoryList(styled))
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    fireEvent.click(screen.getByRole('button', { name: 'Filters' }))
    const dialog = screen.getByRole('dialog', { name: 'Filters' })
    const trigger = within(dialog).getByRole('button', { name: 'Category' })
    expect(trigger).toHaveTextContent('All')
    fireEvent.click(trigger)
    let options = optionsFor('Category')
    expect(options.map((o) => o.textContent)).toEqual(['All', 'Uncategorized', 'Food', 'Coffee', 'Drinks', 'Coffee', 'Travel'])
    expect(options[3]).toHaveClass('pl-8')
    expect(options[2].querySelector('.lucide-utensils')).not.toBeNull()
    expect(options[3].querySelector('.lucide-landmark')).not.toBeNull()
    expect(options[3].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#3B82F6')

    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'coffee' } })
    options = optionsFor('Category')
    expect(options.map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee'])
    fireEvent.click(options[0])
    expect(trigger).toHaveTextContent('Food / Coffee')
    expect(trigger.querySelector('.lucide-landmark')).not.toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: /^Show/ }))
    expect(screen.getByRole('list', { name: 'Active filters' })).toHaveTextContent('Category: Coffee')

    fireEvent.click(screen.getByRole('button', { name: 'Filters · 1' }))
    const reopened = screen.getByRole('dialog', { name: 'Filters' })
    fireEvent.click(within(reopened).getByRole('button', { name: 'Category' }))
    pickOption('Category', 'Uncategorized')
    expect(within(reopened).getByRole('button', { name: 'Category' })).toHaveTextContent('Uncategorized')
    fireEvent.click(within(reopened).getByRole('button', { name: /^Show/ }))
    expect(screen.getByRole('list', { name: 'Active filters' })).toHaveTextContent('Category: Uncategorized')
  })

  it('adds a transaction through the nested category picker with icons and saves the chosen id', async () => {
    const styled = [
      { ...FOOD, icon: 'utensils', color: '#F59E0B' },
      { ...FOOD_COFFEE, icon: 'landmark', color: '#3B82F6' },
      { ...DRINKS, icon: 'car', color: '#10B981' },
      { ...DRINKS_COFFEE, icon: 'gift', color: '#EC4899' },
      TRAVEL,
    ]
    const created: unknown[] = []
    installRow()
    server.use(
      categoryList(styled),
      http.post(`${API}/transactions`, async ({ request }) => {
        created.push(await request.json())
        return HttpResponse.json({ data: fx.transaction1 }, { status: 201 })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    fireEvent.click(screen.getByRole('button', { name: 'Add transaction' }))
    const dialog = screen.getByRole('dialog', { name: 'Add transaction' })
    const trigger = within(dialog).getByRole('button', { name: 'Category' })
    expect(trigger).toHaveTextContent('Uncategorized')
    fireEvent.click(trigger)
    let options = within(screen.getByRole('listbox', { name: 'Category' })).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Uncategorized', 'Food', 'Coffee', 'Drinks', 'Coffee', 'Travel'])
    expect(options[2]).toHaveClass('pl-8')
    expect(options[2].querySelector('.lucide-landmark')).not.toBeNull()
    expect(options[2].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#3B82F6')
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'coffee' } })
    options = within(screen.getByRole('listbox', { name: 'Category' })).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee'])
    fireEvent.click(options[1])
    expect(trigger).toHaveTextContent('Drinks / Coffee')
    expect(trigger.querySelector('.lucide-gift')).not.toBeNull()
    fireEvent.change(within(dialog).getByLabelText('Amount (negative = spending)'), { target: { value: '-12.50' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(created).toHaveLength(1))
    expect(created[0]).toMatchObject({ category_id: DRINKS_COFFEE.id, amount: '-12.50' })
  })

  it('keeps Uncategorized in the add-transaction picker without choosing a category', async () => {
    const created: unknown[] = []
    installRow()
    server.use(
      categoryList(),
      http.post(`${API}/transactions`, async ({ request }) => {
        created.push(await request.json())
        return HttpResponse.json({ data: fx.transaction1 }, { status: 201 })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    fireEvent.click(screen.getByRole('button', { name: 'Add transaction' }))
    const dialog = screen.getByRole('dialog', { name: 'Add transaction' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Category' }))
    pickOption('Category', 'Travel')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Category' }))
    pickOption('Category', 'Uncategorized')
    expect(within(dialog).getByRole('button', { name: 'Category' })).toHaveTextContent('Uncategorized')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(created).toHaveLength(1))
    expect(created[0]).toMatchObject({ category_id: null })
  })

  it('nests the row list, searches same-name paths, selects by id and restores focus (#959)', async () => {
    const { patched } = installRow()
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    const trigger = screen.getAllByRole('button', { name: 'Category for VET CLINIC 22' })[0]
    expect(trigger).toHaveTextContent('Uncategorized')
    fireEvent.click(trigger)
    expect(screen.getByRole('combobox', { name: 'Search categories' })).toHaveFocus()
    const options = optionsFor('Category for VET CLINIC 22')
    expect(options.map((o) => o.textContent)).toEqual(['Uncategorized', 'Food', 'Coffee', 'Drinks', 'Coffee', 'Travel', '+ New category'])
    expect(options[2]).toHaveClass('pl-8')
    expect(options[4]).toHaveClass('pl-8')
    expect(options.at(-1)).toBe(within(screen.getByRole('listbox', { name: 'Category for VET CLINIC 22' })).getByRole('option', { name: '+ New category' }))

    const search = screen.getByRole('combobox', { name: 'Search categories' })
    fireEvent.change(search, { target: { value: 'coffee' } })
    expect(optionsFor('Category for VET CLINIC 22').map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee', '+ New category'])
    pickOption('Category for VET CLINIC 22', 'Drinks / Coffee')
    await waitFor(() => expect(patched).toEqual([{ category_id: 21 }]))
    await waitFor(() => expect(trigger).toHaveAttribute('title', 'Drinks / Coffee'))
    expect(trigger).toHaveFocus()

    fireEvent.click(trigger)
    const searchAgain = screen.getByRole('combobox', { name: 'Search categories' })
    fireEvent.keyDown(searchAgain, { key: 'Escape' })
    expect(screen.queryByRole('listbox', { name: 'Category for VET CLINIC 22' })).toBeNull()
    expect(trigger).toHaveFocus()
    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'travel' } })
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search categories' }), { key: 'Enter' })
    await waitFor(() => expect(patched[1]).toEqual({ category_id: 30 }))
    expect(trigger).toHaveTextContent('Travel')
  })

  it('clears an assigned row category to Uncategorized through the same picker', async () => {
    const { patched } = installRow({ category_id: 11, categorization_method: 'manual' })
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    const trigger = screen.getAllByRole('button', { name: 'Category for VET CLINIC 22' })[0]
    expect(trigger).toHaveTextContent('Coffee')
    expect(trigger).toHaveAttribute('title', 'Food / Coffee')
    fireEvent.click(trigger)
    pickOption('Category for VET CLINIC 22', 'Uncategorized')
    await waitFor(() => expect(patched).toEqual([{ clear_category: true }]))
    await waitFor(() => expect(trigger).toHaveTextContent('Uncategorized'))
  })

  it('opens New category with the search term; cancel, Escape and failure keep the row and focus intact (#959)', async () => {
    const { created, patched } = installRow({}, true)
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    const trigger = screen.getAllByRole('button', { name: 'Category for VET CLINIC 22' })[0]
    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet' } })
    pickOption('Category for VET CLINIC 22', '+ New category')
    let dlg = await screen.findByRole('dialog', { name: 'New category' })
    expect(within(dlg).getByLabelText('Name')).toHaveValue('Pet')
    expect(created).toEqual([])
    expect(patched).toEqual([])
    fireEvent.click(within(dlg).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(trigger).toHaveTextContent('Uncategorized')
    expect(trigger).toHaveFocus()

    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet care' } })
    pickOption('Category for VET CLINIC 22', '+ New category')
    await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(trigger).toHaveTextContent('Uncategorized')
    expect(trigger).toHaveFocus()

    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet care' } })
    pickOption('Category for VET CLINIC 22', '+ New category')
    dlg = await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    expect(await within(dlg).findByRole('alert')).toHaveTextContent('Could not create the category.')
    expect(trigger).toHaveTextContent('Uncategorized')
    expect(patched).toEqual([])
    fireEvent.click(within(dlg).getByRole('button', { name: 'Cancel' }))
    expect(trigger).toHaveFocus()
    expect(created).toHaveLength(1)
  })

  it('creates the category after Create and selects only the originating row with focus back (#959)', async () => {
    const { created, patched } = installRow()
    renderPage(<TransactionsPage />)
    await screen.findByText('VET CLINIC 22')
    const trigger = screen.getAllByRole('button', { name: 'Category for VET CLINIC 22' })[0]
    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet care' } })
    pickOption('Category for VET CLINIC 22', '+ New category')
    const dlg = await screen.findByRole('dialog', { name: 'New category' })
    expect(created).toEqual([])
    expect(patched).toEqual([])
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(created).toEqual([{ name: 'Pet care', parent_id: null }]))
    await waitFor(() => expect(patched).toEqual([{ category_id: PETS.id }]))
    await waitFor(() => expect(trigger).toHaveTextContent('Pet care'))
    expect(trigger).toHaveFocus()
  })

  it('bulk bar nests, searches, sets only checked rows and creates for the originally selected ids (#959)', async () => {
    const rows = [1, 2, 3].map((id) => row(id, `SHOP ${id}`, { merchant_name: `Shop ${id}` }))
    const created: unknown[] = []
    const edits: unknown[] = []
    server.use(
      categoryList(),
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
      http.post(`${API}/categories`, async ({ request }) => {
        const body = await request.json() as { name: string; parent_id?: number | null }
        created.push(body)
        return HttpResponse.json({ data: { ...PETS, name: body.name, parent_id: body.parent_id ?? null } }, { status: 201 })
      }),
      http.post(`${API}/transactions/bulk-edit`, async ({ request }) => {
        const body = await request.json() as { ids: number[]; category_id?: number }
        edits.push(body)
        for (const r of rows) if (body.ids.includes(r.id) && body.category_id) r.category_id = body.category_id
        return HttpResponse.json({ data: { updated: body.ids.length, skipped_split: 0, receipt_id: 1 } })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('Shop 1')
    startSelecting()
    fireEvent.click(screen.getAllByLabelText(/select shop 1/i)[0])
    fireEvent.click(screen.getAllByLabelText(/select shop 2/i)[0])
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    const trigger = within(bar).getByRole('button', { name: 'Set category for selected' })
    expect(trigger).toHaveTextContent('Set category…')
    fireEvent.click(trigger)
    const options = optionsFor('Set category for selected')
    expect(options.map((o) => o.textContent)).toEqual(['Uncategorized', 'Food', 'Coffee', 'Drinks', 'Coffee', 'Travel', '+ New category'])
    expect(options[2]).toHaveClass('pl-8')
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'coffee' } })
    expect(optionsFor('Set category for selected').map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee', '+ New category'])
    pickOption('Set category for selected', 'Drinks / Coffee')
    expect(await screen.findByText('2 transactions moved to Coffee.')).toBeInTheDocument()
    expect(edits[0]).toEqual({ ids: [1, 2], category_id: 21 })
    expect(rows[2].category_id).toBeNull()

    startSelecting()
    fireEvent.click(screen.getAllByLabelText(/select shop 1/i)[0])
    fireEvent.click(screen.getAllByLabelText(/select shop 2/i)[0])
    fireEvent.click(screen.getAllByLabelText(/select shop 3/i)[0])
    const bar2 = screen.getByRole('region', { name: 'Bulk actions' })
    const trigger2 = within(bar2).getByRole('button', { name: 'Set category for selected' })
    fireEvent.click(trigger2)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet' } })
    pickOption('Set category for selected', '+ New category')
    let dlg = await screen.findByRole('dialog', { name: 'New category' })
    expect(within(dlg).getByLabelText('Name')).toHaveValue('Pet')
    fireEvent.click(within(dlg).getByRole('button', { name: 'Cancel' }))
    expect(trigger2).toHaveFocus()
    expect(within(bar2).getByText('3 selected')).toBeInTheDocument()
    expect(created).toEqual([])
    expect(edits).toHaveLength(1)

    fireEvent.click(trigger2)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet' } })
    pickOption('Set category for selected', '+ New category')
    dlg = await screen.findByRole('dialog', { name: 'New category' })
    // Selection changes behind the dialog do not retarget the pending create.
    fireEvent.click(screen.getAllByLabelText(/select shop 3/i)[0])
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(created).toEqual([{ name: 'Pet', parent_id: null }]))
    await waitFor(() => expect(edits[1]).toEqual({ ids: [1, 2, 3], category_id: PETS.id }))
  })

  it('describes bulk clearing honestly for mixed ordinary and system rows while keeping clear_category (#767)', async () => {
    const rows = [
      row(1, 'SHOP 1', { merchant_name: 'Shop 1', category_id: 11 as number | null, categorization_method: 'manual' }),
      row(2, 'OPENING ROW', { merchant_name: 'Opening Row', category_id: RECONCILIATION.id as number | null,
        categorization_method: 'manual', kind: 'flow' }),
    ]
    const edits: unknown[] = []
    server.use(
      categoryList([...nested, RECONCILIATION]),
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
      http.post(`${API}/transactions/bulk-edit`, async ({ request }) => {
        const body = await request.json() as { ids: number[]; clear_category?: boolean }
        edits.push(body)
        // The server keeps a reconciliation row back in its system category.
        rows[0].category_id = null
        rows[1].category_id = RECONCILIATION.id
        return HttpResponse.json({ data: { updated: 2, skipped_split: 0, receipt_id: 1 } })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('Shop 1')
    startSelecting()
    fireEvent.click(screen.getByLabelText(/select all \d+ selectable transactions on this page/i))
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(bar).getByRole('button', { name: 'Set category for selected' }))
    pickOption('Set category for selected', 'Uncategorized')
    expect(await screen.findByText('Cleared category on 2 transactions.')).toBeInTheDocument()
    expect(screen.queryByText(/set to Uncategorized/i)).toBeNull()
    expect(edits).toEqual([{ ids: [1, 2], clear_category: true }])
    expect(screen.getAllByRole('button', { name: 'Category for SHOP 1' })[0]).toHaveTextContent('Uncategorized')
    expect(screen.getAllByRole('button', { name: 'Category for OPENING ROW' })[0]).toHaveTextContent('Reconciliation')
  })

  it('disables only the pending bulk picker while the edit is in flight and keeps selection on failure (#959)', async () => {
    const rows = [row(1, 'SHOP 1'), row(2, 'SHOP 2')]
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    let fail = false
    server.use(
      categoryList(),
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
      http.post(`${API}/transactions/bulk-edit`, async () => {
        await gate
        if (fail) return HttpResponse.json({ error: 'boom', code: 'BROKEN' }, { status: 500 })
        return HttpResponse.json({ data: { updated: 1, skipped_split: 0, receipt_id: 1 } })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('SHOP 1')
    startSelecting()
    fireEvent.click(screen.getAllByLabelText(/select shop 1/i)[0])
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    const trigger = within(bar).getByRole('button', { name: 'Set category for selected' })
    fireEvent.click(trigger)
    pickOption('Set category for selected', 'Travel')
    await waitFor(() => expect(trigger).toBeDisabled())
    expect(trigger).toHaveTextContent('Set category…')
    release()
    expect(await screen.findByText('1 transaction moved to Travel.')).toBeInTheDocument()

    fail = true
    let releaseFail!: () => void
    const failGate = new Promise<void>((resolve) => { releaseFail = resolve })
    server.use(http.post(`${API}/transactions/bulk-edit`, async () => {
      await failGate
      return HttpResponse.json({ error: 'boom', code: 'BROKEN' }, { status: 500 })
    }))
    startSelecting()
    fireEvent.click(screen.getAllByLabelText(/select shop 2/i)[0])
    const barFail = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(barFail).getByRole('button', { name: 'Set category for selected' }))
    pickOption('Set category for selected', 'Food')
    await waitFor(() => expect(within(barFail).getByRole('button', { name: 'Set category for selected' })).toBeDisabled())
    releaseFail()
    await waitFor(() => expect(within(barFail).getByRole('button', { name: 'Set category for selected' })).toBeEnabled())
    expect(within(barFail).getByText('1 selected')).toBeInTheDocument()
    expect(screen.getByText('boom')).toBeInTheDocument()
  })
})
