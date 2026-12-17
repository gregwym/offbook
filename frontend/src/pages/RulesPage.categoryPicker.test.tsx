import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { RulesPage } from './RulesPage'

const API = '/api/v1'
const FOOD = { ...fx.categoryGroceries, id: 10, name: 'Food', slug: 'food', parent_id: null }
const FOOD_COFFEE = { ...fx.categoryGroceries, id: 11, name: 'Coffee', slug: 'food-coffee', parent_id: 10 }
const DRINKS = { ...fx.categoryGroceries, id: 20, name: 'Drinks', slug: 'drinks', parent_id: null }
const DRINKS_COFFEE = { ...fx.categoryGroceries, id: 21, name: 'Coffee', slug: 'drinks-coffee', parent_id: 20 }
const TRAVEL = { ...fx.categoryGroceries, id: 30, name: 'Travel', slug: 'travel', parent_id: null }
const PETS = { ...fx.categoryGroceries, id: 77, name: 'Pets', slug: 'pets', is_system: false, user_id: 1, parent_id: null }
const nested = [FOOD, FOOD_COFFEE, DRINKS, DRINKS_COFFEE, TRAVEL]

function optionsFor(name: string) {
  return within(screen.getByRole('listbox', { name })).getAllByRole('option')
}

function pickOption(name: string, option: string) {
  fireEvent.click(within(screen.getByRole('listbox', { name })).getByRole('option', { name: option }))
}

function install(failCreate = false) {
  const created: unknown[] = []
  const rules: unknown[] = []
  server.use(
    http.get(`${API}/categories`, () => HttpResponse.json({ data: nested, total: nested.length })),
    http.post(`${API}/categories`, async ({ request }) => {
      const body = await request.json() as { name: string; parent_id?: number | null }
      created.push(body)
      if (failCreate) return HttpResponse.json({ error: 'Could not create the category.', code: 'BROKEN' }, { status: 500 })
      return HttpResponse.json({ data: { ...PETS, name: body.name, parent_id: body.parent_id ?? null } }, { status: 201 })
    }),
    http.post(`${API}/categorization-rules`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      rules.push(body)
      return HttpResponse.json({ data: { ...fx.rule1, id: 99, ...body } }, { status: 201 })
    }),
  )
  return { created, rules }
}

async function openNewRule() {
  renderPage(<RulesPage />)
  fireEvent.click(await screen.findByRole('button', { name: /new rule/i }))
  return screen.getByRole('dialog', { name: 'New rule' })
}

describe('Rule form nested category picker (#959)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('nests options, searches same-name paths and selects by id from the keyboard without saving early', async () => {
    const { rules } = install()
    const dlg = await openNewRule()
    const trigger = within(dlg).getByRole('button', { name: 'Category' })
    expect(trigger).toHaveTextContent('— pick one —')
    fireEvent.click(trigger)
    expect(screen.getByRole('combobox', { name: 'Search categories' })).toHaveFocus()
    const options = optionsFor('Category')
    expect(options.map((o) => o.textContent)).toEqual([
      '— pick one —', 'Keep current category', 'Food', 'Coffee', 'Drinks', 'Coffee', 'Travel', '+ New category',
    ])
    expect(options[3]).toHaveClass('pl-8')
    expect(options[5]).toHaveClass('pl-8')
    expect(options.at(-1)).toBe(within(screen.getByRole('listbox', { name: 'Category' })).getByRole('option', { name: '+ New category' }))
    const search = screen.getByRole('combobox', { name: 'Search categories' })
    fireEvent.change(search, { target: { value: 'coffee' } })
    expect(optionsFor('Category').map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee', '+ New category'])
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(trigger).toHaveTextContent('Drinks / Coffee')
    expect(trigger).toHaveFocus()
    expect(rules).toHaveLength(0)
    expect(screen.getByRole('dialog', { name: 'New rule' })).toBeInTheDocument()

    fireEvent.click(trigger)
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search categories' }), { key: 'Escape' })
    expect(screen.queryByRole('listbox', { name: 'Category' })).toBeNull()
    expect(trigger).toHaveFocus()

    fireEvent.change(within(dlg).getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'COFFEE' } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(rules).toHaveLength(1))
    expect(rules[0]).toMatchObject({ pattern: 'COFFEE', category_id: DRINKS_COFFEE.id })
  })

  it('creates a category only on Create, selects it in the form with focus, and leaves rule submit to its own button', async () => {
    const { created, rules } = install()
    const dlg = await openNewRule()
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
    expect(rules).toEqual([])

    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet' } })
    pickOption('Category', '+ New category')
    newDlg = await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.click(within(newDlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(created).toEqual([{ name: 'Pet', parent_id: null }]))
    await waitFor(() => expect(trigger).toHaveTextContent('Pet'))
    expect(trigger).toHaveFocus()
    expect(rules).toEqual([])
    expect(screen.getByRole('dialog', { name: 'New rule' })).toBeInTheDocument()

    fireEvent.change(within(dlg).getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'PET' } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(rules).toHaveLength(1))
    expect(rules[0]).toMatchObject({ pattern: 'PET', category_id: PETS.id })
  })

  it('keeps the value and picker usable when category creation fails and still validates an empty pick', async () => {
    const { created, rules } = install(true)
    const dlg = await openNewRule()
    fireEvent.change(within(dlg).getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'PET' } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Create' }))
    expect(await within(dlg).findByText(/Pick a category, or Keep current category/)).toBeVisible()
    expect(created).toEqual([])
    expect(rules).toEqual([])

    const trigger = within(dlg).getByRole('button', { name: 'Category' })
    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'Pet' } })
    pickOption('Category', '+ New category')
    const newDlg = await screen.findByRole('dialog', { name: 'New category' })
    fireEvent.click(within(newDlg).getByRole('button', { name: 'Create' }))
    expect(await within(newDlg).findByRole('alert')).toHaveTextContent('Could not create the category.')
    expect(trigger).toHaveTextContent('— pick one —')
    fireEvent.click(within(newDlg).getByRole('button', { name: 'Cancel' }))
    expect(trigger).toHaveFocus()
    expect(created).toHaveLength(1)
    expect(rules).toEqual([])
  })
})
