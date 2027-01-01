import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import { useAuthStore } from '../store/authStore'
import { BudgetsPage } from './BudgetsPage'

const API = '/api/v1'
const FOOD = { ...fx.categoryGroceries, id: 10, name: 'Food', slug: 'food', parent_id: null }
const FOOD_COFFEE = { ...fx.categoryGroceries, id: 11, name: 'Coffee', slug: 'food-coffee', parent_id: 10 }
const DRINKS = { ...fx.categoryGroceries, id: 20, name: 'Drinks', slug: 'drinks', parent_id: null }
const DRINKS_COFFEE = { ...fx.categoryGroceries, id: 21, name: 'Coffee', slug: 'drinks-coffee', parent_id: 20 }
const TRAVEL = { ...fx.categoryGroceries, id: 30, name: 'Travel', slug: 'travel', parent_id: null }
const CUSTOM = { ...fx.categoryGroceries, id: 60, name: 'My Custom', slug: 'my-custom', is_system: false, user_id: 1, parent_id: null }
const PETS = { ...fx.categoryGroceries, id: 77, name: 'Pets', slug: 'pets', is_system: false, user_id: 1, parent_id: null }
const nested = [FOOD, FOOD_COFFEE, DRINKS, DRINKS_COFFEE, TRAVEL]

function optionsFor(name: string) {
  return within(screen.getByRole('listbox', { name })).getAllByRole('option')
}

function pickOption(name: string, option: string) {
  fireEvent.click(within(screen.getByRole('listbox', { name })).getByRole('option', { name: option }))
}

async function openNewBudget() {
  renderPage(<BudgetsPage />)
  fireEvent.click(await screen.findByRole('button', { name: 'New budget' }))
  return screen.getByRole('dialog', { name: 'New budget' })
}

describe('Budgets page nested category picker (#959)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('nests personal categories, searches same-name paths and saves the selected id', async () => {
    const bodies: unknown[] = []
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: nested, total: nested.length })),
      http.post(`${API}/budgets`, async ({ request }) => {
        bodies.push(await request.json())
        return HttpResponse.json({ data: { ...fx.budget1, category_id: DRINKS_COFFEE.id } }, { status: 201 })
      }),
    )
    const dlg = await openNewBudget()
    const trigger = within(dlg).getByRole('button', { name: 'Category' })
    expect(trigger).toHaveTextContent('— pick one —')
    fireEvent.click(trigger)
    expect(screen.getByRole('combobox', { name: 'Search categories' })).toHaveFocus()
    const options = optionsFor('Category')
    expect(options.map((o) => o.textContent)).toEqual([
      '— pick one —', 'Food', 'Coffee', 'Drinks', 'Coffee', 'Travel', '+ New category',
    ])
    expect(options[2]).toHaveClass('pl-8')
    expect(options[4]).toHaveClass('pl-8')
    expect(options.at(-1)).toBe(within(screen.getByRole('listbox', { name: 'Category' })).getByRole('option', { name: '+ New category' }))
    const search = screen.getByRole('combobox', { name: 'Search categories' })
    fireEvent.change(search, { target: { value: 'coffee' } })
    expect(optionsFor('Category').map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee', '+ New category'])
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(trigger).toHaveTextContent('Drinks / Coffee')
    expect(trigger).toHaveFocus()
    expect(bodies).toEqual([])
    fireEvent.click(trigger)
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search categories' }), { key: 'Escape' })
    expect(screen.queryByRole('listbox', { name: 'Category' })).toBeNull()
    expect(trigger).toHaveFocus()
    expect(screen.getByRole('dialog', { name: 'New budget' })).toBeInTheDocument()

    fireEvent.change(within(dlg).getByLabelText('Amount (USD)'), { target: { value: '200' } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toMatchObject({ category_id: DRINKS_COFFEE.id, amount: '200' })
  })

  it('creates a personal category only on Create, selects it with focus, and keeps budget saving separate', async () => {
    const created: unknown[] = []
    const budgets: unknown[] = []
    let failCreate = true
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: nested, total: nested.length })),
      http.post(`${API}/categories`, async ({ request }) => {
        const body = await request.json() as { name: string; parent_id?: number | null }
        created.push(body)
        if (failCreate) return HttpResponse.json({ error: 'Could not create the category.', code: 'BROKEN' }, { status: 500 })
        return HttpResponse.json({ data: { ...PETS, name: body.name, parent_id: body.parent_id ?? null } }, { status: 201 })
      }),
      http.post(`${API}/budgets`, async ({ request }) => {
        budgets.push(await request.json())
        return HttpResponse.json({ data: fx.budget1 }, { status: 201 })
      }),
    )
    const dlg = await openNewBudget()
    const trigger = within(dlg).getByRole('button', { name: 'Category' })
    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet' } })
    pickOption('Category', '+ New category')
    let newDlg = await screen.findByRole('dialog', { name: 'New category' })
    expect(within(newDlg).getByLabelText('Name')).toHaveValue('Pet')
    fireEvent.click(within(newDlg).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(trigger).toHaveTextContent('— pick one —')
    expect(trigger).toHaveFocus()
    expect(created).toEqual([])
    expect(budgets).toEqual([])

    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet' } })
    pickOption('Category', '+ New category')
    newDlg = await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.click(within(newDlg).getByRole('button', { name: 'Create' }))
    expect(await within(newDlg).findByRole('alert')).toHaveTextContent('Could not create the category.')
    expect(trigger).toHaveTextContent('— pick one —')
    expect(budgets).toEqual([])
    fireEvent.click(within(newDlg).getByRole('button', { name: 'Cancel' }))
    expect(trigger).toHaveFocus()

    failCreate = false
    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet' } })
    pickOption('Category', '+ New category')
    newDlg = await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.click(within(newDlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(created).toHaveLength(2))
    await waitFor(() => expect(trigger).toHaveTextContent('Pet'))
    expect(trigger).toHaveFocus()
    expect(budgets).toEqual([])
    expect(screen.getByRole('dialog', { name: 'New budget' })).toBeInTheDocument()

    fireEvent.change(within(dlg).getByLabelText('Amount (USD)'), { target: { value: '75' } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(budgets).toHaveLength(1))
    expect(budgets[0]).toMatchObject({ category_id: PETS.id, amount: '75' })
  })

  it('lets a household budget pick the shared custom category too', async () => {
    setHouseholdScope(10)
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...nested, CUSTOM], total: nested.length + 1 })),
      http.get(`${API}/budgets`, () => HttpResponse.json({ data: [], total: 0 })),
    )
    renderPage(<BudgetsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'New shared budget' }))
    const dlg = screen.getByRole('dialog', { name: 'New shared budget' })
    const trigger = within(dlg).getByRole('button', { name: 'Category' })
    fireEvent.click(trigger)
    const options = optionsFor('Category').map((o) => o.textContent)
    expect(options).toEqual(['— pick one —', 'Food', 'Coffee', 'Drinks', 'Coffee', 'Travel', 'My Custom', '+ New category'])
    expect(optionsFor('Category')[2]).toHaveClass('pl-8')
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Category' })).getByRole('option', { name: 'My Custom' }))
    expect(trigger).toHaveTextContent('My Custom')
    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'coffee' } })
    expect(optionsFor('Category').map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee', '+ New category'])
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search categories' }), { key: 'Escape' })
    expect(screen.getByRole('dialog', { name: 'New shared budget' })).toBeInTheDocument()
  })

  it('shows categories changed in another session as soon as the page returns to the foreground', async () => {
    let current = [
      { ...DRINKS, icon: 'car', color: '#10B981' },
      { ...DRINKS_COFFEE, icon: 'gift', color: '#EC4899' },
      TRAVEL,
    ]
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: current, total: current.length })),
      http.get(`${API}/budgets`, () => HttpResponse.json({ data: [], total: 0 })),
    )
    renderPage(<BudgetsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'New budget' }))
    const dlg = screen.getByRole('dialog', { name: 'New budget' })
    const trigger = within(dlg).getByRole('button', { name: 'Category' })
    fireEvent.click(trigger)
    expect(optionsFor('Category').map((o) => o.textContent)).toEqual(['— pick one —', 'Drinks', 'Coffee', 'Travel', '+ New category'])

    // Another session renames Drinks, renames and restyles its child, and
    // moves Travel under it; no reload or revisit happens here.
    current = [
      { ...DRINKS, name: 'Beverages', icon: 'car', color: '#10B981' },
      { ...DRINKS_COFFEE, name: 'Latte', icon: 'landmark', color: '#3B82F6' },
      { ...TRAVEL, parent_id: DRINKS.id, icon: 'plane', color: '#8B5CF6' },
    ]
    window.dispatchEvent(new Event('focus'))
    await waitFor(() => expect(optionsFor('Category').map((o) => o.textContent)).toEqual([
      '— pick one —', 'Beverages', 'Latte', 'Travel', '+ New category',
    ]))
    const options = optionsFor('Category')
    expect(options[2]).toHaveClass('pl-8')
    expect(options[2].querySelector('.lucide-landmark')).not.toBeNull()
    expect(options[2].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#3B82F6')
    expect(options[3]).toHaveClass('pl-8')
    expect(options[3].querySelector('.lucide-plane')).not.toBeNull()
    fireEvent.click(options[2])
    expect(trigger).toHaveTextContent('Beverages / Latte')
    expect(trigger.querySelector('.lucide-landmark')).not.toBeNull()
  })

  it('shows the shared custom category but no create option to an ordinary member', async () => {
    setHouseholdScope(10)
    useAuthStore.setState({ user: { id: 2, is_admin: false } })
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...nested, CUSTOM], total: nested.length + 1 })),
      http.get(`${API}/budgets`, () => HttpResponse.json({ data: [], total: 0 })),
    )
    renderPage(<BudgetsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'New shared budget' }))
    const dlg = screen.getByRole('dialog', { name: 'New shared budget' })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Category' }))
    const options = optionsFor('Category').map((o) => o.textContent)
    expect(options).toContain('My Custom')
    expect(options).not.toContain('+ New category')
  })
})
