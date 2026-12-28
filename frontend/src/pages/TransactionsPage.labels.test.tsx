import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { defaultCategoryColor } from '../lib/categoryColor'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import type { Category } from '../types/category'
import type { Transaction } from '../types/transaction'
import { TransactionsPage } from './TransactionsPage'

const API = '/api/v1'
const LONG_ACCOUNT = 'Joint Household Emergency Savings Account With A Very Long Name'
const BROKERAGE_ACCOUNT = 'Long Named Taxable Brokerage Account For Household'

const blue = { ...fx.account1, id: 1, name: 'Blue Checking' }
const long = { ...fx.account1, id: 2, name: LONG_ACCOUNT }
const brokerage = { ...fx.account1, id: 3, name: BROKERAGE_ACCOUNT, account_type: 'investment' as const, positions: [] }

const groceries: Category = { ...fx.categoryGroceries, id: 1, name: 'Groceries', color: '#84CC16', icon: 'shopping-cart' }
const utilities: Category = { ...fx.categoryGroceries, id: 2, name: 'Utilities', slug: 'utilities', color: '#EAB308', icon: 'zap' }
const custom: Category = {
  ...fx.categoryGroceries, id: 3, name: 'Custom Snack', slug: 'custom-snack', color: defaultCategoryColor(3), is_system: false, user_id: 1,
}
const sells: Category = {
  ...fx.categoryGroceries, id: 4, name: 'Investment Sells', slug: 'investment-sells', color: '#7C3AED', icon: 'arrow-up-from-line',
}
const categories = [groceries, utilities, custom, sells]
const syn = { ...fx.assetUSD, id: 2, kind: 'equity' as const, symbol: 'SYN', precision: 4 }

const base = { ...fx.transaction1, merchant_name: null, description_clean: null, tags: [] as string[], asset_id: 1 }
const sameDay = '2026-07-02'
const rows: Transaction[] = [
  {
    ...base, id: 101, account_id: 1, description: 'QA Cafe Blue', merchant_name: 'Same Cafe',
    category_id: 2, amount: '-42.00', transaction_date: sameDay, pending: true, tags: ['reimbursable'],
  },
  {
    ...base, id: 102, account_id: 2, description: 'QA Cafe Long', merchant_name: 'Same Cafe',
    category_id: 1, amount: '-42.00', transaction_date: sameDay,
  },
  { ...base, id: 103, account_id: 2, description: 'QA Uncategorized', category_id: null, amount: '-9.99', transaction_date: sameDay },
  { ...base, id: 104, account_id: 1, description: 'QA Custom Snack', category_id: 3, amount: '-5.50', transaction_date: sameDay },
  {
    ...base, id: 105, account_id: 1, description: 'QA Split', category_id: 1, amount: '-20.00', transaction_date: sameDay,
    splits: [
      { id: 1, transaction_id: 105, category_id: 1, amount: '-12.00' },
      { id: 2, transaction_id: 105, category_id: 2, amount: '-8.00' },
    ],
  },
  { ...base, id: 106, account_id: 1, description: 'QA Adjustment', kind: 'adjustment', category_id: null, amount: '4.00', transaction_date: sameDay },
  {
    ...base, id: 201, account_id: 3, description: 'QA Trade Sec', kind: 'trade_leg', asset_id: 2,
    category_id: 4, amount: '-0.5', transaction_date: sameDay, transfer_pair_id: 202,
  },
  {
    ...base, id: 202, account_id: 3, description: 'QA Trade Cash', kind: 'trade_leg', asset_id: 1,
    category_id: 4, amount: '25.00', transaction_date: sameDay, transfer_pair_id: 201,
  },
]

function installApi() {
  let state = rows.map((t) => ({ ...t }))
  const bulkBodies: unknown[] = []
  server.use(
    http.get(`${API}/accounts`, () => HttpResponse.json({ data: [blue, long, brokerage], total: 3 })),
    http.get(`${API}/categories`, () => HttpResponse.json({ data: categories, total: categories.length })),
    http.get(`${API}/assets`, () => HttpResponse.json({ data: [fx.assetUSD, syn], total: 2 })),
    http.get(`${API}/transactions`, ({ request }) => {
      const params = new URL(request.url).searchParams
      if (params.has('unsettled')) return HttpResponse.json({ data: [], total: 0 })
      let data = state
      if (params.get('account_id')) data = data.filter((t) => t.account_id === Number(params.get('account_id')))
      if (params.get('asset_id')) data = data.filter((t) => t.asset_id === Number(params.get('asset_id')))
      return HttpResponse.json({ data, total: data.length })
    }),
    http.patch(`${API}/transactions/:id`, async ({ params, request }) => {
      const body = await request.json() as { category_id?: number; clear_category?: boolean }
      const id = Number(params.id)
      state = state.map((t) => t.id === id
        ? { ...t, category_id: body.clear_category ? null : body.category_id ?? t.category_id, categorization_method: 'manual' }
        : t)
      return HttpResponse.json({ data: state.find((t) => t.id === id) })
    }),
    http.post(`${API}/transactions/bulk-edit`, async ({ request }) => {
      const body = await request.json() as { ids: number[]; category_id?: number; clear_category?: boolean; hidden?: boolean }
      bulkBodies.push(body)
      state = state.map((t) => body.ids.includes(t.id)
        ? {
            ...t,
            category_id: body.clear_category ? null : body.category_id ?? t.category_id,
            hidden_at: body.hidden === undefined ? t.hidden_at : body.hidden ? '2026-07-03T00:00:00Z' : null,
          }
        : t)
      return HttpResponse.json({ data: { updated: body.ids.length, skipped_split: 0, receipt_id: 1 } })
    }),
  )
  return { get rows() { return state }, bulkBodies }
}

function rowFor(label: string) {
  return screen.getByRole('button', { name: `Open ${label}` }).closest('[role="row"]') as HTMLElement
}

function accountMarks(row: HTMLElement, name: string) {
  return Array.from(row.querySelectorAll<HTMLElement>(`span[title="${name}"]`))
}

function stripOf(label: string) {
  const strip = rowFor(label).querySelector<HTMLElement>('.category-strip')
  expect(strip, `category strip for ${label}`).not.toBeNull()
  return strip!
}

function stripColorMatches(strip: HTMLElement, hex: string, rgb: string) {
  const value = `${strip.style.background} ${strip.style.backgroundColor}`.toLowerCase()
  expect(value.includes(hex.toLowerCase()) || value.includes(rgb.toLowerCase()), `strip color ${value}`).toBe(true)
}

describe('TransactionsPage account and category labels', () => {
  beforeEach(() => {
    resetStores()
  })

  it('keeps one account mark per row, a category strip at the left edge, and drops repeated names in one-account lists', async () => {
    installApi()
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findAllByText('Same Cafe')

    // Browsing has no selection checkboxes or selection column.
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.getByRole('button', { name: 'Select', })).toBeInTheDocument()

    for (const [label, name] of [
      ['QA Cafe Blue', 'Blue Checking'], ['QA Cafe Long', LONG_ACCOUNT], ['QA Uncategorized', LONG_ACCOUNT],
    ] as const) {
      const marks = accountMarks(rowFor(label), name)
      expect(marks, `${label} shows an inline and a wide account mark`).toHaveLength(2)
      const inline = marks.find((el) => !el.classList.contains('hidden'))!
      const wide = marks.find((el) => el.classList.contains('hidden'))!
      // The inline mark is visible below @4xl (phone and medium containers) and
      // long names can wrap instead of pushing the amount away.
      expect(inline).toHaveClass('inline', '@4xl:hidden', 'wrap-anywhere')
      expect(inline).not.toHaveClass('@2xl:inline')
      // The wide mark is the separate Account column only from @4xl up.
      expect(wide).toHaveClass('hidden', '@4xl:block')
      expect(marks.every((el) => el.getAttribute('title') === name)).toBe(true)
    }

    // A strip in the category's own color, including a custom category's
    // stable default (#1164); neutral where there is no single category.
    stripColorMatches(stripOf('QA Cafe Blue'), '#EAB308', 'rgb(234, 179, 8)')
    stripColorMatches(stripOf('QA Cafe Long'), '#84CC16', 'rgb(132, 204, 22)')
    stripColorMatches(stripOf('QA Custom Snack'), defaultCategoryColor(3), 'rgb(139, 92, 246)')
    for (const label of ['QA Uncategorized', 'QA Split']) {
      expect(stripOf(label).style.background, `${label} strip is neutral`).toBe('')
      expect(stripOf(label).style.backgroundColor, `${label} strip is neutral`).toBe('')
    }

    const trade = rowFor('Sell SYN')
    expect(accountMarks(trade, BROKERAGE_ACCOUNT)).toHaveLength(2)
    expect(trade).toHaveTextContent('SYN')
    expect(trade).toHaveTextContent('$25.00')
    expect(trade).toHaveTextContent('Investment Sells')
    expect(trade.querySelector('.category-chip, .dot')).toBeNull()
    stripColorMatches(trade.querySelector<HTMLElement>('.category-strip')!, '#7C3AED', 'rgb(124, 58, 237)')

    // Filtering to one account removes the per-row marks and the column.
    fireEvent.click(screen.getByRole('button', { name: 'Filters' }))
    fireEvent.change(screen.getByLabelText('Account'), { target: { value: '2' } })
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Filters' })).getByRole('button', { name: /^Show/ }))
    const header = await screen.findByRole('region', { name: `Account ${LONG_ACCOUNT}` })
    expect(within(screen.getByRole('table')).queryByText(LONG_ACCOUNT)).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'Account' })).toBeNull()
    // The strip stays on the shared list in a one-account view.
    stripColorMatches(stripOf('QA Cafe Long'), '#84CC16', 'rgb(132, 204, 22)')

    // Clearing the filter brings the mark back once per row.
    fireEvent.click(within(header).getByRole('button', { name: 'All accounts' }))
    await screen.findByRole('columnheader', { name: 'Account' })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Open QA Cafe Blue' })).toBeInTheDocument())
    expect(accountMarks(rowFor('QA Cafe Blue'), 'Blue Checking')).toHaveLength(2)
    // The drawer still names the account in full for the long name.
    fireEvent.click(screen.getByRole('button', { name: 'Open QA Cafe Long' }))
    const drawer = screen.getByRole('dialog', { name: 'Transaction QA Cafe Long' })
    expect(within(drawer).getByText(LONG_ACCOUNT)).toBeInTheDocument()
  })

  it('keeps readable plain category text, updates the strip with the category, and never uses a dot or tint', async () => {
    installApi()
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findAllByText('Same Cafe')

    const yellowTrigger = screen.getAllByRole('button', { name: 'Category for QA Cafe Blue' })[0]
    expect(yellowTrigger).toHaveTextContent('Utilities')
    expect(yellowTrigger.querySelector('.dot, .category-chip')).toBeNull()
    expect(yellowTrigger.querySelector('span')?.getAttribute('style')).toBeNull()
    // No duplicate category icon tile is stacked beside the row.
    expect(rowFor('QA Cafe Blue').querySelector('span.inline-grid')).toBeNull()
    expect(rowFor('QA Cafe Blue')).toHaveTextContent('Pending')
    expect(within(rowFor('QA Cafe Blue')).getByRole('button', { name: 'Show transactions tagged reimbursable' })).toBeInTheDocument()

    const uncategorized = screen.getAllByRole('button', { name: 'Category for QA Uncategorized' })[0]
    expect(uncategorized).toHaveTextContent('Uncategorized')
    expect(uncategorized.querySelector('.dot, .category-chip')).toBeNull()
    expect(stripOf('QA Uncategorized').style.background).toBe('')

    // Picking a category updates its text and the strip together and closes the list.
    fireEvent.click(uncategorized)
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Category for QA Uncategorized' })).getByRole('option', { name: 'Groceries' }))
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Category for QA Uncategorized' })[0]).toHaveTextContent('Groceries'))
    stripColorMatches(stripOf('QA Uncategorized'), '#84CC16', 'rgb(132, 204, 22)')
    expect(screen.queryByRole('listbox', { name: 'Category for QA Uncategorized' })).toBeNull()
    // It still opens and closes.
    fireEvent.click(screen.getAllByRole('button', { name: 'Category for QA Uncategorized' })[0])
    expect(screen.getByRole('listbox', { name: 'Category for QA Uncategorized' })).toBeInTheDocument()
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search categories' }), { key: 'Escape' })
    expect(screen.queryByRole('listbox', { name: 'Category for QA Uncategorized' })).toBeNull()
  })

  it('starts with no checkboxes, enters selection mode on Select, exits clean on Cancel, and bulk edits back to browsing', async () => {
    const api = installApi()
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findAllByText('Same Cafe')

    expect(screen.queryByRole('checkbox')).toBeNull()
    const select = screen.getByRole('button', { name: 'Select', })

    // Enter selection: only selectable flows get a checkbox; trades and non-flow rows stay blank.
    fireEvent.click(select)
    const all = screen.getByLabelText('Select all 5 selectable transactions on this page')
    expect(all).toBeInTheDocument()
    expect(screen.getByLabelText('Select QA Cafe Blue')).toBeEnabled()
    expect(screen.queryByLabelText('Select QA Adjustment')).toBeNull()
    expect(screen.queryByLabelText('Select Sell SYN')).toBeNull()
    // The mixed page states its scope before any row is checked.
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(bar).toHaveTextContent('0 selected of 5 selectable on this page')
    expect(within(bar).queryByRole('button', { name: 'Set category for selected' })).toBeNull()
    fireEvent.click(all)
    expect(bar).toHaveTextContent('5 selected of 5 selectable on this page')
    fireEvent.click(screen.getByLabelText('Select QA Cafe Blue'))
    expect(bar).toHaveTextContent('4 selected of 5 selectable on this page')
    expect(all).toBePartiallyChecked()
    fireEvent.click(all)
    expect(bar).toHaveTextContent('5 selected of 5 selectable on this page')
    expect(all).toBeChecked()

    // Cancel clears the old selection without writing; entering again has no old checks.
    fireEvent.click(screen.getByRole('button', { name: 'Cancel', }))
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByRole('region', { name: 'Bulk actions' })).toBeNull()
    expect(api.bulkBodies).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: 'Select', }))
    expect(screen.getByLabelText('Select QA Cafe Blue')).not.toBeChecked()
    expect(screen.getByRole('region', { name: 'Bulk actions' })).toHaveTextContent('0 selected of 5 selectable on this page')

    // Changing the filter drops a selection that is no longer on screen.
    fireEvent.click(screen.getByLabelText('Select QA Cafe Blue'))
    expect(screen.getByRole('region', { name: 'Bulk actions' })).toHaveTextContent('1 selected')
    fireEvent.click(screen.getByRole('button', { name: 'Filters', }))
    fireEvent.change(screen.getByLabelText('Account'), { target: { value: '2' } })
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Filters' })).getByRole('button', { name: /^Show/ }))
    await screen.findByRole('region', { name: `Account ${LONG_ACCOUNT}` })
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Bulk actions' })).toBeNull())
    fireEvent.click(screen.getByRole('button', { name: 'All accounts' }))
    await screen.findAllByText('Same Cafe')
    expect(screen.queryByRole('checkbox')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Select', }))
    expect(screen.getByLabelText('Select QA Cafe Blue')).not.toBeChecked()

    // A completed bulk edit leaves selection mode and returns to browsing.
    fireEvent.click(screen.getByLabelText('Select QA Uncategorized'))
    const editBar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(editBar).getByRole('button', { name: 'Set category for selected' }))
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Set category for selected' })).getByRole('option', { name: 'Groceries' }))
    expect(await screen.findByText('1 transaction moved to Groceries.')).toBeInTheDocument()
    expect(api.bulkBodies).toEqual([{ ids: [103], category_id: 1 }])
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByRole('region', { name: 'Bulk actions' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Select', })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Category for QA Uncategorized' })[0]).toHaveTextContent('Groceries')
  })
})
