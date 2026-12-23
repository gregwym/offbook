import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { delay, http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import type { TransactionListFilter } from '../api/transactions'
import { useTransactionsStore } from '../store/transactionsStore'
import { TransactionsPage } from './TransactionsPage'

const API = '/api/v1'

// A row the bank named and nobody renamed: the raw string is its name.
const bankRow = { ...fx.transaction1, merchant_name: null, description_clean: null }

describe('TransactionsPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('renders the transaction list without a stuck loading state or error banner', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
  })

  it('has no Possible transfers entry and never requests transfer candidates', async () => {
    let candidateRequests = 0
    server.use(
      http.get(`${API}/transfers/candidates`, () => {
        candidateRequests += 1
        return HttpResponse.json({ data: [], total: 0 })
      }),
    )
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(screen.queryByRole('button', { name: /possible transfers/i })).not.toBeInTheDocument()
    expect(screen.queryByText(/possible transfer/i)).not.toBeInTheDocument()
    expect(candidateRequests).toBe(0)
  })

  it('focuses the transaction named in the URL', async () => {
    let requestedTransaction: string | null = null
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        requestedTransaction ??= new URL(request.url).searchParams.get('transaction_id')
        return HttpResponse.json({ data: [{ ...fx.transaction1, id: 42 }], total: 1 })
      }),
    )
    renderPage(<TransactionsPage />, '/?transaction=42')
    await expectHealthySmoke()
    await waitFor(() => expect(requestedTransaction).toBe('42'))
    expect(document.getElementById('transaction-42')).toHaveAttribute('data-focused', 'true')
    expect(screen.getByRole('button', { name: 'Show all transactions' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /remove filter Transaction #42/i })).toBeInTheDocument()
  })
})

describe('TransactionsPage categories by hand', () => {
  beforeEach(() => {
    resetStores()
  })

  it('keeps the existing transaction row editor as the manual category path while pending', async () => {
    const row = { ...fx.transaction1, id: 71, description: 'ALDER FERRY', description_clean: 'ALDER FERRY',
      merchant_name: 'Alder Ferry', source: 'plaid', pending: true, category_id: null, categorization_method: null,
      amount: '-23.000000000000000000' }
    let body: unknown = null
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })),
      http.patch(`${API}/transactions/71`, async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ data: { ...row, category_id: fx.categoryGroceries.id, categorization_method: 'manual' } })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('Alder Ferry')
    const picker = screen.getAllByRole('button', { name: 'Category for ALDER FERRY' })[0]
    fireEvent.click(picker)
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Category for ALDER FERRY' })).getByRole('option', { name: 'Groceries' }))
    await waitFor(() => expect(body).toEqual({ category_id: fx.categoryGroceries.id }))
    expect(screen.getAllByText('pending', { exact: true }).length).toBeGreaterThan(0)
  })

  // What the AI is not sure about waits in Organize; the button says how many.
  it('counts the unsettled transactions on Organize and follows a category picked here', async () => {
    const row = { ...fx.transaction1, id: 72, description: 'OPEN CAFE', category_id: null, categorization_method: null }
    let unsettled = 3
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const count = new URL(request.url).searchParams.get('unsettled') === 'true'
        return HttpResponse.json(count ? { data: [], total: unsettled } : { data: [row], total: 1 })
      }),
      http.patch(`${API}/transactions/72`, async () => {
        await delay(30)
        unsettled = 2
        return HttpResponse.json({ data: { ...row, category_id: 1, categorization_method: 'manual' } })
      }),
    )
    renderPage(<TransactionsPage />)
    expect(await screen.findByRole('button', { name: 'Organize transactions · 3' })).toBeInTheDocument()
    fireEvent.click(screen.getAllByRole('button', { name: 'Category for OPEN CAFE' })[0])
    fireEvent.click(within(screen.getByRole('listbox')).getByRole('option', { name: 'Groceries' }))
    expect(await screen.findByRole('button', { name: 'Organize transactions · 2' })).toBeInTheDocument()
    expect(screen.queryByText(/review/i)).toBeNull()
  })
})

// #463: a Transfer-category row is excluded from spending (#461) and the list
// must say so; other categories get no such chip.
describe('TransactionsPage transfer chip (#463)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('flags only Transfer-category flow rows as not in spending', async () => {
    const transferCat = { ...fx.categoryGroceries, id: 9, name: 'Transfer', slug: 'transfer' }
    const rows = [
      { ...bankRow, id: 11, description: 'CARD PAYMENT', category_id: 9 },
      { ...bankRow, id: 13, description: 'GROCER', category_id: 1 },
    ]
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...fx.categories, transferCat], total: 3 })),
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
    )

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findByText('CARD PAYMENT')

    expect(screen.getAllByText('not in spending')).toHaveLength(1)
    expect(screen.getByText('CARD PAYMENT').parentElement).toHaveTextContent('not in spending')
  })

  // #513: a pending row is marked, and says its edits carry over on posting.
  it('marks only pending rows and explains that edits carry over', async () => {
    const rows = [
      { ...bankRow, id: 31, description: 'CORNER CAFE', source: 'plaid', pending: true },
      { ...bankRow, id: 32, description: 'POSTED GROCER', source: 'plaid', pending: false },
    ]
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })))

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findByText('CORNER CAFE')

    const chips = screen.getAllByText('pending', { exact: true })
    expect(chips).toHaveLength(1)
    expect(screen.getByText('CORNER CAFE').parentElement).toContainElement(chips[0])
    expect(chips[0]).toHaveAttribute('title', 'Your bank hasn’t posted this yet. Your edits will carry over when it posts.')
    expect(screen.getByText('POSTED GROCER').parentElement).not.toHaveTextContent(/pending/i)
  })

  it('hides and unhides a flow row via PATCH and shows a hidden chip', async () => {
    const rows = [{ ...bankRow, id: 21, description: 'ONE OFF', hidden_at: null }]
    let body: unknown = null
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: 1 })),
      http.patch(`${API}/transactions/21`, async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ data: { ...rows[0], hidden_at: '2026-05-05T00:00:00Z' } })
      }),
    )

    renderPage(<TransactionsPage />)
    await screen.findByText('ONE OFF')
    expect(screen.queryByText('hidden')).toBeNull()

    chooseRowAction('ONE OFF', 'Hide ONE OFF')
    await screen.findByText('hidden')
    expect(body).toEqual({ hidden: true })
    fireEvent.click(screen.getAllByRole('button', { name: 'More actions for ONE OFF' })[0])
    expect(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Unhide ONE OFF' })).toBeInTheDocument()
  })

  // #643: a transfer leg is already out of spending, so it offers no Hide;
  // a leg hidden before it paired can still be unhidden.
  it('offers no Hide on transfer legs, but keeps Unhide on a hidden one', async () => {
    const transferCat = { ...fx.categoryGroceries, id: 9, name: 'Transfer', slug: 'transfer' }
    const rows = [
      { ...bankRow, id: 42, description: 'CARD PAYMENT', category_id: 9, hidden_at: null },
      { ...bankRow, id: 43, description: 'OLD HIDDEN LEG', category_id: 9, hidden_at: '2026-05-05T00:00:00Z' },
      { ...bankRow, id: 44, description: 'GROCER', category_id: 1, hidden_at: null },
    ]
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...fx.categories, transferCat], total: 3 })),
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
    )

    renderPage(<TransactionsPage />)
    await screen.findAllByText('not in spending')
    const menuLabels = (label: string) => {
      fireEvent.click(screen.getAllByRole('button', { name: `More actions for ${label}` })[0])
      const names = within(screen.getByRole('menu')).getAllByRole('menuitem').map((i) => i.getAttribute('aria-label'))
      fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
      return names
    }
    expect(menuLabels('CARD PAYMENT')).not.toContain('Hide CARD PAYMENT')
    expect(menuLabels('OLD HIDDEN LEG')).toContain('Unhide OLD HIDDEN LEG')
    expect(menuLabels('GROCER')).toContain('Hide GROCER')
  })

  // ONB-01: an empty ledger with no filters is a first-run state with a next
  // step; with filters it offers a one-click way back to the full list.
  it('distinguishes an empty ledger from filters hiding everything', async () => {
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<TransactionsPage />)
    expect(await screen.findByText('No transactions yet.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /add or import more|add your first account/i })).toHaveAttribute(
      'href',
      '/accounts/add',
    )

    fireEvent.change(screen.getByPlaceholderText(/description or merchant/i), { target: { value: 'zzz' } })
    expect(await screen.findByText('No transactions match these filters.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /clear filters/i }))
    expect(await screen.findByText('No transactions yet.')).toBeInTheDocument()
  })
})

// #518: on mobile only Search shows up front; Account/Category/From/To sit
// behind a Filters toggle (md:hidden) so the list stays above the fold.
describe('TransactionsPage mobile filter toggle (#518)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('keeps secondary filters collapsed below md until the toggle opens them', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    const toggle = screen.getByRole('button', { name: /^filters/i })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveClass('md:hidden')
    const fromField = screen.getByText('From', { selector: 'span' }).closest('label')!
    expect(fromField).toHaveClass('hidden', 'md:block')
    expect(screen.getByPlaceholderText(/description or merchant/i).closest('label')).toHaveClass('block')

    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(fromField).toHaveClass('block')
    expect(fromField).not.toHaveClass('hidden')

    fireEvent.change(fromField.querySelector('input')!, { target: { value: '2026-01-01' } })
    expect(toggle).toHaveTextContent('· 1')
  })

  // #554: an active filter no longer re-opens the stack; a removable chip
  // says what is applied instead.
  it('stays collapsed with a filter set and shows a removable chip', async () => {
    useTransactionsStore.setState({ filter: { tag: 'reimbursable' } })
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    const toggle = screen.getByRole('button', { name: /^filters/i })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveTextContent('· 1')
    const chips = screen.getByRole('list', { name: 'Active filters' })
    expect(chips).toHaveClass('md:hidden')
    fireEvent.click(within(chips).getByRole('button', { name: 'Remove filter Tag: reimbursable' }))
    expect(screen.queryByRole('list', { name: 'Active filters' })).not.toBeInTheDocument()
    expect(toggle).not.toHaveTextContent('· 1')
  })
})

// #544: tags show as chips; a chip filters the list by ?tag=, and the row's
// Tags action opens the editor and refreshes the list after saving.
describe('TransactionsPage tags (#544)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('filters by a tag chip and edits a row’s tags', async () => {
    const rows = [
      { ...bankRow, id: 41, description: 'HOTEL ROMA', tags: ['vacation'] },
      { ...bankRow, id: 42, description: 'GROCER', tags: [] },
    ]
    const seenTags: (string | null)[] = []
    let patched: unknown = null
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const tag = new URL(request.url).searchParams.get('tag')
        seenTags.push(tag)
        const data = tag ? rows.filter((r) => r.tags.includes(tag)) : rows
        return HttpResponse.json({ data, total: data.length })
      }),
      http.patch(`${API}/transactions/42`, async ({ request }) => {
        patched = await request.json()
        return HttpResponse.json({ data: { ...rows[1], tags: ['Work trip'] } })
      }),
    )

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findByText('GROCER')

    fireEvent.click(screen.getByRole('button', { name: 'Show transactions tagged vacation' }))
    await waitFor(() => expect(screen.queryByText('GROCER')).toBeNull())
    expect(seenTags).toContain('vacation')
    const tagSelect = screen.getByText('Tag', { selector: 'span' }).closest('label')!.querySelector('select')!
    expect(tagSelect).toHaveValue('vacation')
    expect(screen.getByRole('button', { name: /^filters/i })).toHaveTextContent('· 1')

    fireEvent.change(tagSelect, { target: { value: '' } })
    await screen.findByText('GROCER')

    chooseRowAction('GROCER', 'Tags for GROCER')
    const dialog = await screen.findByRole('dialog', { name: 'Tags for GROCER' })
    expect(dialog).toHaveTextContent('No tags yet.')
    fireEvent.click(screen.getByRole('button', { name: 'Add tag Work trip' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save tags' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(patched).toEqual({ tags: ['Work trip'] })
  })
})

// #569: a row with a note shows a "note" chip (tooltip on desktop, written
// out on a phone) that opens Edit details.
describe('TransactionsPage notes (#569)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows the note and opens Edit details from the chip', async () => {
    const row = { ...fx.transaction1, id: 52, description: 'NOTE CAFE', notes: 'Coffee with Sam', tags: [] }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    const chip = await screen.findByRole('button', { name: 'Note: Coffee with Sam. Edit details for NOTE CAFE' })
    expect(chip).toHaveAttribute('title', 'Coffee with Sam')
    // Phone layout: the note itself is the tap target.
    expect(screen.getByRole('button', { name: 'Coffee with Sam' })).toBeInTheDocument()
    fireEvent.click(chip)
    expect(await screen.findByRole('dialog', { name: 'Edit details' })).toBeInTheDocument()
    expect(screen.getByLabelText('Notes')).toHaveValue('Coffee with Sam')
  })
})

// #554: on a phone the row keeps the category inline and folds the
// rest into one "More actions" menu with keyboard support.
describe('TransactionsPage row actions menu (#554)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('opens a menu of secondary actions, moves focus in and back out', async () => {
    const row = { ...fx.transaction1, id: 51, description: 'CORNER CAFE', tags: [] }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findAllByText('CORNER CAFE')

    // One trigger per layout (phone block + desktop cell); jsdom renders both.
    const triggers = screen.getAllByRole('button', { name: 'More actions for CORNER CAFE' })
    expect(triggers).toHaveLength(2)
    const more = triggers[0]
    expect(more).toHaveAttribute('aria-haspopup', 'menu')
    expect(more).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(more)
    const menu = screen.getByRole('menu', { name: 'Actions for CORNER CAFE' })
    // Portalled out of the table so a dimmed (hidden) row can't cover it.
    expect(menu.closest('table')).toBeNull()
    // A scroll queued while bringing the trigger into view can arrive after opening.
    fireEvent.scroll(window)
    expect(menu).toBeInTheDocument()
    const items = within(menu).getAllByRole('menuitem')
    expect(items.map((i) => i.getAttribute('aria-label'))).toEqual([
      'Edit details for CORNER CAFE',
      'Create rule from CORNER CAFE',
      'Split CORNER CAFE',
      'Tags for CORNER CAFE',
      'Hide CORNER CAFE',
      'Delete CORNER CAFE',
    ])
    expect(items[0]).toHaveFocus()
    fireEvent.keyDown(menu, { key: 'ArrowUp' })
    expect(items[5]).toHaveFocus()
    fireEvent.keyDown(menu, { key: 'Escape' })
    expect(screen.queryByRole('menu')).toBeNull()
    expect(more).toHaveFocus()

    fireEvent.click(more)
    const rect = more.getBoundingClientRect()
    more.getBoundingClientRect = () => ({ ...rect, top: rect.top - 43 })
    fireEvent.scroll(window)
    expect(screen.queryByRole('menu')).toBeNull()

    // Edit details (#569) opens the merchant/notes dialog.
    fireEvent.click(more)
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Edit details for CORNER CAFE' }))
    expect(await screen.findByRole('dialog', { name: 'Edit details' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'Edit details' })).toBeNull()

    // Choosing an item closes the menu and runs the action.
    fireEvent.click(more)
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Tags for CORNER CAFE' }))
    expect(screen.queryByRole('menu')).toBeNull()
    expect(await screen.findByRole('dialog', { name: 'Tags for CORNER CAFE' })).toBeInTheDocument()
  })
})

// #563: on desktop every row action sits in the same menu as on a phone, so the actions cell is one line of controls.
describe('TransactionsPage desktop row actions (#563)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows More actions inline, nothing else', async () => {
    const row = { ...fx.transaction1, id: 52, description: 'DESK CAFE', tags: [] }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await screen.findAllByText('DESK CAFE')

    const desktopCell = screen.getAllByRole('button', { name: 'More actions for DESK CAFE' })[1].closest('td')!
    expect(within(desktopCell).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual([
      'More actions for DESK CAFE',
    ])
    fireEvent.click(within(desktopCell).getByRole('button', { name: 'More actions for DESK CAFE' }))
    expect(within(screen.getByRole('menu')).getAllByRole('menuitem').map((i) => i.getAttribute('aria-label'))).toEqual([
      'Edit details for DESK CAFE',
      'Create rule from DESK CAFE',
      'Split DESK CAFE',
      'Tags for DESK CAFE',
      'Hide DESK CAFE',
      'Delete DESK CAFE',
    ])
  })
})

function chooseRowAction(label: string, name: string) {
  fireEvent.click(screen.getAllByRole('button', { name: `More actions for ${label}` })[0])
  fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name }))
}

describe('TransactionsPage bulk edit (#567)', () => {
  beforeEach(() => {
    resetStores()
  })

  function installBulkApi() {
    const rows = [1, 2, 3].map((id) => ({
      ...fx.transaction1,
      id,
      description: `SHOP ${id}`,
      merchant_name: `Shop ${id}`,
      category_id: null as number | null,
      hidden_at: null as string | null,
    }))
    const bodies: unknown[] = []
    const receipts: typeof rows[] = []
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
      http.post(`${API}/transactions/bulk-edit`, async ({ request }) => {
        const body = (await request.json()) as { ids: number[]; category_id?: number; hidden?: boolean }
        bodies.push(body)
        const before = rows.filter((t) => body.ids.includes(t.id)).map((t) => ({ ...t }))
        receipts.push(before)
        for (const t of rows) {
          if (!body.ids.includes(t.id)) continue
          if (body.category_id !== undefined) t.category_id = body.category_id
          if (body.hidden !== undefined) t.hidden_at = body.hidden ? '2026-10-21T00:00:00Z' : null
        }
        return HttpResponse.json({ data: { updated: before.length, skipped_split: 0, receipt_id: receipts.length } })
      }),
      http.post(`${API}/changes/:id/undo`, ({ params }) => {
        const before = receipts[Number(params.id) - 1]
        for (const row of before) Object.assign(rows.find((r) => r.id === row.id)!, row)
        return HttpResponse.json({ data: { restored: before.length, kept: 0, kept_categories: 0 } })
      }),
    )
    return { rows, bodies }
  }

  it('sets one category on the selected rows and undoes it', async () => {
    const { rows, bodies } = installBulkApi()
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')

    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(bar).getByRole('button', { name: 'Set category for selected' }))
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Set category for selected' })).getByRole('option', { name: 'Groceries' }))

    expect(await screen.findByText('3 transactions moved to Groceries.')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ ids: [1, 2, 3], category_id: fx.categoryGroceries.id })
    expect(rows.every((t) => t.category_id === fx.categoryGroceries.id)).toBe(true)
    expect(screen.queryByRole('region', { name: 'Bulk actions' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(await screen.findByText('Undone: 3 transactions restored.')).toBeInTheDocument()
    expect(rows.every((t) => t.category_id === null)).toBe(true)
    await expectHealthySmoke()
  })

  it('offers the undo again when it failed', async () => {
    const { rows } = installBulkApi()
    server.use(http.post(`${API}/changes/:id/undo`, () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 }), { once: true }))
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')
    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(bar).getByRole('button', { name: 'Set category for selected' }))
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Set category for selected' })).getByRole('option', { name: 'Groceries' }))
    await screen.findByText('3 transactions moved to Groceries.')

    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(await screen.findByText(/boom/)).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Undo' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(await screen.findByText('Undone: 3 transactions restored.')).toBeInTheDocument()
    expect(rows.every((t) => t.category_id === null)).toBe(true)
  })

  it('hides the selection, then offers Unhide for hidden rows', async () => {
    const { bodies } = installBulkApi()
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')

    fireEvent.click(screen.getAllByRole('checkbox', { name: /select shop 2/i })[0])
    let bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(within(bar).queryByRole('button', { name: /unhide/i })).not.toBeInTheDocument()
    fireEvent.click(within(bar).getByRole('button', { name: /^hide$/i }))
    expect(await screen.findByText('1 transaction hidden from spending and budgets.')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ ids: [2], hidden: true })

    fireEvent.click(screen.getAllByRole('checkbox', { name: /select shop 2/i })[0])
    bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(within(bar).queryByRole('button', { name: /^hide$/i })).not.toBeInTheDocument()
    fireEvent.click(within(bar).getByRole('button', { name: /unhide/i }))
    expect(await screen.findByText('1 transaction back in spending and budgets.')).toBeInTheDocument()
  })

  // #643: bulk Hide leaves transfer legs out of the request and the count,
  // and doesn't appear when only transfers are selected.
  it('bulk Hide skips transfer legs', async () => {
    const { rows, bodies } = installBulkApi()
    Object.assign(rows[0], { category_id: 9 })
    server.use(http.get(`${API}/categories`, () => HttpResponse.json({
      data: [...fx.categories, { ...fx.categoryGroceries, id: 9, name: 'Transfer', slug: 'transfer' }], total: 3,
    })))
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')

    fireEvent.click(screen.getAllByRole('checkbox', { name: /select shop 1/i })[0])
    let bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(within(bar).queryByRole('button', { name: /^hide$/i })).not.toBeInTheDocument()

    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    bar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(bar).getByRole('button', { name: /^hide$/i }))
    expect(await screen.findByText('2 transactions hidden from spending and budgets.')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ ids: [2, 3], hidden: true })
    expect(rows[0].hidden_at).toBeNull()
  })

  it('shows the failure banner and keeps the selection when the edit fails', async () => {
    installBulkApi()
    server.use(http.post(`${API}/transactions/bulk-edit`, () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })))
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')
    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    fireEvent.click(within(screen.getByRole('region', { name: 'Bulk actions' })).getByRole('button', { name: /^hide$/i }))
    await waitFor(() => expect(document.querySelector('.border-red-200.bg-red-50')).not.toBeNull())
    expect(screen.getByText('3 selected')).toBeInTheDocument()
  })
})

// Spending drill-down (#571): a link from Insights/Budgets lands on the rows
// behind the figure, with their total, and the view survives a reload.
describe('TransactionsPage spending drill-down', () => {
  beforeEach(() => {
    resetStores()
  })

  it('seeds the spending lens from the URL and shows the figure it explains', async () => {
    const seen: URLSearchParams[] = []
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        // How many are unsettled is a separate query.
        if (!q.has('unsettled')) seen.push(q)
        return HttpResponse.json({
          data: fx.transactions,
          total: fx.transactions.length,
          ...(q.get('spending') === 'true' ? { spend_total: '123.45' } : {}),
        })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?spending=1&category_id=1&from=2026-10-01&to=2026-10-31')

    const banner = await screen.findByRole('region', { name: /spending drill-down/i })
    await waitFor(() => expect(within(banner).getByText(/Groceries/)).toBeInTheDocument())
    expect(within(banner).getByTestId('spend-total')).toHaveTextContent('123.45')
    const last = seen[seen.length - 1]
    expect(last.get('spending')).toBe('true')
    expect(last.get('category_id')).toBe('1')
    expect(last.get('from')).toBe('2026-10-01')
    expect(last.get('to')).toBe('2026-10-31')

    fireEvent.click(within(banner).getByRole('button', { name: /show all transactions/i }))
    await waitFor(() => expect(screen.queryByRole('region', { name: /spending drill-down/i })).not.toBeInTheDocument())
    await waitFor(() => {
      const q = seen[seen.length - 1]
      expect(q.get('spending')).toBeNull()
      expect(q.get('category_id')).toBeNull()
      expect(q.get('from')).toBeNull()
    })
  })

  it('passes a group budget drill-down subcategories through and names them (#596)', async () => {
    const produce = { ...fx.categoryGroceries, id: 7, parent_id: 1, name: 'Produce', slug: 'produce', is_system: false }
    const subcats: (string | null)[] = []
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...fx.categories, produce], total: 3 })),
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        if (q.get('spending')) subcats.push(q.get('subcategory_ids'))
        return HttpResponse.json({ data: fx.transactions, total: 1, spend_total: '20' })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?spending=1&category_id=1&subcategory_ids=7&from=2026-10-01&to=2026-10-31')
    const banner = await screen.findByRole('region', { name: /spending drill-down/i })
    await waitFor(() => expect(within(banner).getByText('Groceries (incl. Produce)')).toBeInTheDocument())
    await waitFor(() => expect(subcats.length).toBeGreaterThan(0))
    expect(subcats.every((v) => v === '7')).toBe(true)
  })

  it('passes a merchant drill-down through and labels the banner with it', async () => {
    let merchant: string | null = null
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        if (!q.has('unsettled')) merchant = q.get('merchant')
        return HttpResponse.json({ data: fx.transactions, total: 1, spend_total: '9.99' })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?spending=1&merchant=Blue+Bottle&from=2026-10-01&to=2026-10-31')
    const banner = await screen.findByRole('region', { name: /spending drill-down/i })
    expect(within(banner).getByText('Blue Bottle')).toBeInTheDocument()
    await waitFor(() => expect(merchant).toBe('Blue Bottle'))
  })
})

// #579: rows lead with the name the user recognises; the bank string stays visible.
describe('TransactionsPage row name (#579)', () => {
  beforeEach(() => {
    resetStores()
  })

  function rowFor(text: string) {
    return screen.getAllByText(text)[0].closest('tr')!
  }

  it('leads with the merchant, then the cleaned name, then the bank string', async () => {
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({
        data: [
          { ...fx.transaction1, id: 61, description: 'QAEDIT SQ *BLUE BTL 0415', description_clean: 'Sq Blue Btl', merchant_name: 'Blue Bottle' },
          { ...fx.transaction1, id: 62, description: 'TST* CORNER 22', description_clean: 'Corner Bakery', merchant_name: null },
          { ...fx.transaction1, id: 63, description: 'ACH DEPOSIT 991', description_clean: null, merchant_name: '' },
        ],
        total: 3,
      })),
    )
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findAllByText('Blue Bottle')

    const first = rowFor('Blue Bottle')
    // Primary label is the first cell after the checkbox/date; it carries the merchant.
    const primary = first.querySelector('td:nth-child(3) span.font-medium')!
    expect(primary).toHaveTextContent('Blue Bottle')
    // The raw bank string is still in the row (desktop column + phone meta line).
    expect(within(first).getAllByText('QAEDIT SQ *BLUE BTL 0415').length).toBeGreaterThan(0)
    // Accessible names keep the bank string so existing journeys still address the row.
    expect(within(first).getAllByRole('button', { name: 'Category for QAEDIT SQ *BLUE BTL 0415' }).length).toBeGreaterThan(0)

    const second = rowFor('Corner Bakery')
    expect(second.querySelector('td:nth-child(3) span.font-medium')).toHaveTextContent('Corner Bakery')
    expect(within(second).getAllByText('TST* CORNER 22').length).toBeGreaterThan(0)

    const third = rowFor('ACH DEPOSIT 991')
    expect(third.querySelector('td:nth-child(3) span.font-medium')).toHaveTextContent('ACH DEPOSIT 991')
    // No secondary repeat in the phone meta line when the name is the bank string.
    // The bank string is the name, so it isn't repeated in the column or meta line.
    expect(within(third).getAllByText('ACH DEPOSIT 991')).toHaveLength(1)
  })
})

describe('TransactionsPage account filter (#657)', () => {
  beforeEach(() => {
    resetStores()
  })

  function LocationProbe() {
    const loc = useLocation()
    return <div data-testid="location">{loc.pathname + loc.search}</div>
  }

  it('reads account_id from the URL over the stored filter and shows the account header', async () => {
    const card = { ...fx.account1, id: 3, name: 'QAM Card', account_type: 'credit_card' as const, balance: '-12341.700000000000000000' }
    const seen: (string | null)[] = []
    server.use(
      http.get(`${API}/accounts`, () => HttpResponse.json({ data: [fx.account1, card], total: 2 })),
      http.get(`${API}/transactions`, ({ request }) => {
        const id = new URL(request.url).searchParams.get('account_id')
        seen.push(id)
        const rows = id === '3' ? [{ ...fx.transaction1, account_id: 3 }] : fx.transactions
        return HttpResponse.json({ data: rows, total: rows.length })
      }),
    )
    // The store remembers another account; the URL must win.
    useTransactionsStore.setState({ filter: { account_id: 1 } })
    render(
      <MemoryRouter initialEntries={['/transactions?account_id=3']}>
        <TransactionsPage />
        <LocationProbe />
      </MemoryRouter>,
    )
    const header = await screen.findByRole('region', { name: 'Account QAM Card' })
    expect(within(header).getByLabelText('Account balance')).toHaveTextContent(/^-12,341\.70 USD$/)
    expect(within(header).getByRole('link', { name: 'Reconciliation' })).toHaveAttribute('href', '/accounts/3/reconciliation')
    // A credit card is a manual cash-style account: its balance can be updated.
    expect(within(header).getByRole('button', { name: 'Update balance' })).toBeTruthy()
    expect(screen.getByLabelText('Account')).toHaveValue('3')
    await waitFor(() => expect(useTransactionsStore.getState().filter.account_id).toBe(3))
    expect(seen).toContain('3')
    await waitFor(() => expect(useTransactionsStore.getState().transactions.every((t) => t.account_id === 3)).toBe(true))

    // Clearing the account drops the parameter and the header.
    fireEvent.click(within(header).getByRole('button', { name: 'All accounts' }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/transactions$/))
    expect(screen.queryByRole('region', { name: 'Account QAM Card' })).toBeNull()
    await waitFor(() => expect(useTransactionsStore.getState().filter.account_id).toBeUndefined())
  })

  it('restores the stored account into the URL when none is given', async () => {
    useTransactionsStore.setState({ filter: { account_id: 1 } })
    render(
      <MemoryRouter initialEntries={['/transactions']}>
        <TransactionsPage />
        <LocationProbe />
      </MemoryRouter>,
    )
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/transactions?account_id=1'))
    expect(await screen.findByRole('region', { name: 'Account Checking' })).toBeTruthy()
  })
})


// #675: on one account's list the Account column / phone suffix that would
// repeat its name goes away.
describe('TransactionsPage account column under a filter (#675)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('hides the Account column until the filter clears', async () => {
    const card = { ...fx.account1, id: 3, name: 'QAM Card', account_type: 'credit_card' as const }
    server.use(
      http.get(`${API}/accounts`, () => HttpResponse.json({ data: [fx.account1, card], total: 2 })),
      http.get(`${API}/transactions`, ({ request }) => {
        const one = new URL(request.url).searchParams.get('account_id') === '3'
        const rows = one ? [{ ...fx.transaction1, account_id: 3 }] : fx.transactions
        return HttpResponse.json({ data: rows, total: rows.length })
      }),
    )
    render(
      <MemoryRouter initialEntries={['/transactions?account_id=3']}>
        <TransactionsPage />
      </MemoryRouter>,
    )
    await screen.findByRole('region', { name: 'Account QAM Card' })
    expect(screen.queryByRole('columnheader', { name: 'Account' })).toBeNull()
    // The phone meta line no longer repeats the account name.
    const table = screen.getByRole('table')
    expect(within(table).queryByText(/· QAM Card/)).toBeNull()

    // Clearing the filter brings both back.
    fireEvent.click(screen.getByRole('button', { name: 'All accounts' }))
    expect(await screen.findByRole('columnheader', { name: 'Account' })).toBeTruthy()
  })
})

// #696: deleting a bank-synced row opens the shared dialog (not a native
// confirm) and a row the bank sent back after a delete says so.
describe('TransactionsPage bank-synced delete (#696)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('confirms a synced delete in the dialog and sends the DELETE', async () => {
    const row = { ...fx.transaction1, id: 61, description: 'SYNCED CAFE', merchant_name: null, description_clean: null, source: 'plaid' as const, tags: [] }
    let deleted: string | undefined
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: deleted ? [] : [row], total: deleted ? 0 : 1 })),
      http.delete(`${API}/transactions/:id`, ({ params }) => {
        deleted = String(params.id)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    fireEvent.click(screen.getAllByRole('button', { name: 'More actions for SYNCED CAFE' })[0])
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Delete SYNCED CAFE' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete this bank transaction?' })
    expect(within(dialog).getByRole('button', { name: 'Hide instead' })).toBeInTheDocument()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(deleted).toBe('61'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('explains a row the bank sent again after the user deleted it, until it has a category', async () => {
    const row = { ...fx.transaction1, id: 62, description: 'BACK CAFE', source: 'plaid' as const, categorization_method: 'guess', restored_after_user_delete_at: '2026-10-11T00:00:00Z', tags: [] }
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })),
      http.patch(`${API}/transactions/62`, () => HttpResponse.json({ data: { ...row, categorization_method: 'manual' } })),
    )
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(await screen.findByText(/You deleted this, then your bank sent it again/)).toBeInTheDocument()
    fireEvent.click(screen.getAllByRole('button', { name: 'Category for BACK CAFE' })[0])
    fireEvent.click(within(screen.getByRole('listbox')).getByRole('option', { name: 'Income' }))
    await waitFor(() => expect(screen.queryByText(/your bank sent it again/)).toBeNull())
  })
})

// #702: the pager is noise when everything fits on one page (or nothing
// matches); it only appears once there is a second page to go to.
describe('TransactionsPage pagination (#702)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('hides Prev/Next on a single page and on an empty list', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(screen.queryByRole('navigation', { name: 'Pagination' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Next' })).not.toBeInTheDocument()

    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [], total: 0 })))
    fireEvent.change(screen.getByPlaceholderText(/description or merchant/i), { target: { value: 'zzz' } })
    expect(await screen.findByText('No transactions match these filters.')).toBeInTheDocument()
    expect(screen.queryByRole('navigation', { name: 'Pagination' })).not.toBeInTheDocument()
  })

  it('shows Prev/Next once there is more than one page', async () => {
    const pageSize = useTransactionsStore.getState().pageSize
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [fx.transaction1], total: pageSize + 1 })),
    )
    renderPage(<TransactionsPage />)
    const pager = await screen.findByRole('navigation', { name: 'Pagination' })
    expect(within(pager).getByText('Page 1 / 2')).toBeInTheDocument()
    expect(within(pager).getByRole('button', { name: 'Prev' })).toBeDisabled()
    expect(within(pager).getByRole('button', { name: 'Next' })).toBeEnabled()
  })

  it('pages global activities without dropping filters and rejects invalid page numbers', async () => {
    const queries: URLSearchParams[] = []
    server.use(http.get(`${API}/transactions`, ({ request }) => {
      const q = new URL(request.url).searchParams
      if (!q.has('unsettled')) queries.push(q)
      return HttpResponse.json({ data: [{ ...bankRow, description: `Fixture ${q.get('offset')}` }], total: 551 })
    }))
    useTransactionsStore.setState({ filter: { from: '2026-01-01', to: '2026-02-01', search: 'Fixture' } })
    renderPage(<TransactionsPage />)
    const pager = within(await screen.findByRole('navigation', { name: 'Pagination' }))
    const click = (name: string) => fireEvent.click(pager.getByRole('button', { name }))
    const input = pager.getByRole('spinbutton', { name: 'Go to page' })
    for (const value of ['', '0', '2.5', '13']) {
      fireEvent.change(input, { target: { value } })
      click('Go')
      expect(input).toBeInvalid()
    }
    input.focus()
    fireEvent.change(input, { target: { value: '4' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    await screen.findByText('Fixture 150')
    expect(input).toHaveFocus()
    click('Forward 5 pages')
    await screen.findByText('Fixture 400')
    click('Back 5 pages')
    await screen.findByText('Fixture 150')
    click('Last page')
    await screen.findByText('Fixture 550')
    expect(pager.getByRole('button', { name: 'Next' })).toBeDisabled()
    click('First page')
    await screen.findByText('Fixture 0')
    expect(queries.map(q => q.get('offset'))).toEqual(['0', '150', '400', '150', '550', '0'])
    for (const q of queries) {
      expect(Object.fromEntries(q)).toMatchObject({
        group_trades: 'true', from: '2026-01-01', to: '2026-02-01', search: 'Fixture', limit: '50',
      })
    }
  })

  it('gives Search two columns of the desktop filter row', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(screen.getByPlaceholderText(/description or merchant/i).closest('label')).toHaveClass('md:col-span-2')
  })
})

// #708: a write that empties the current page (the sole row on page 2 of
// 51) must land the user on a real page of what still matches, not on an
// empty page that has no Prev.
describe('TransactionsPage stale page after a shrinking write (#708)', () => {
  beforeEach(() => {
    resetStores()
  })

  // 51 uncategorized rows, listed under the filters given.
  async function openPage2(filter: TransactionListFilter = {}) {
    const rows = Array.from({ length: 51 }, (_, i) => ({
      ...fx.transaction1, id: i + 1, description: `PAGED ${i + 1}`, merchant_name: null, description_clean: null,
      category_id: null as number | null,
    }))
    const listCalls: URLSearchParams[] = []
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        if (q.has('unsettled')) return HttpResponse.json({ data: [], total: 0 })
        listCalls.push(q)
        const data = rows.filter((t) => t.description.includes(q.get('search') ?? '') && (q.get('category_id') !== 'null' || t.category_id == null))
        const offset = Number(q.get('offset') ?? 0)
        return HttpResponse.json({ data: data.slice(offset, offset + 50), total: data.length })
      }),
      http.delete(`${API}/transactions/51`, () => {
        rows.pop()
        return new HttpResponse(null, { status: 204 })
      }),
      http.post(`${API}/transactions/bulk-edit`, async ({ request }) => {
        const body = (await request.json()) as { ids: number[]; category_id: number }
        for (const t of rows) if (body.ids.includes(t.id)) t.category_id = body.category_id
        return HttpResponse.json({ data: { updated: body.ids.length, skipped_split: 0, undo: [] } })
      }),
    )
    useTransactionsStore.setState({ filter })
    renderPage(<TransactionsPage />)
    await screen.findByText('51 total')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Pagination' })).getByRole('button', { name: 'Next' }))
    await screen.findByText('PAGED 51')
    await waitFor(() => expect(screen.queryByText('PAGED 1')).not.toBeInTheDocument())
    return listCalls
  }

  it('returns to the previous page after deleting its only successor, with the search kept', async () => {
    const listCalls = await openPage2({ search: 'PAGED' })
    fireEvent.click(screen.getAllByRole('button', { name: 'More actions for PAGED 51' })[0])
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Delete PAGED 51' }))
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByText('PAGED 1')).toBeVisible()
    // 50 fit on one page now: #702's no-pager presentation at a valid page.
    expect(screen.queryByRole('navigation', { name: 'Pagination' })).not.toBeInTheDocument()
    expect(listCalls.at(-1)?.get('search')).toBe('PAGED')
    expect(listCalls.at(-1)?.get('offset')).toBe('0')
  })

  it('a bulk edit that empties page 2 steps back to a real page', async () => {
    await openPage2({ category_id: null })
    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    fireEvent.click(within(screen.getByRole('region', { name: 'Bulk actions' })).getByRole('button', { name: 'Set category for selected' }))
    fireEvent.click(within(screen.getByRole('listbox')).getByRole('option', { name: 'Groceries' }))
    expect(await screen.findByText('PAGED 1')).toBeInTheDocument()
    expect(screen.getByText('50 total')).toBeInTheDocument()
  })
})
