import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Link, MemoryRouter, useLocation, useNavigate } from 'react-router-dom'
import { delay, http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { improvement } from '../test/organize'
import { server } from '../test/server'
import { expectHealthySmoke, leftAt, renderPage, resetStores } from '../test/testUtils'
import { useAuthStore } from '../store/authStore'
import { useTransactionsStore } from '../store/transactionsStore'
import { keepSharedTime, sharedChoice } from '../lib/keptViews'
import { periodOf } from '../lib/period'
import { dayBefore } from '../lib/spendingLink'
import { todayISO } from '../lib/today'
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

  it('updates reading statements in the import window opened from transactions', async () => {
    const reading = { id: 412, account_id: fx.account1.id, status: 'processing', phase: 'extracting', source: 'pdf', file_name: 'plan.pdf', dispatch_state: 'received', rows_total: 0, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:01Z', summary: { state: 'reading', new_count: 0 } }
    const ready = { ...reading, status: 'extracted', phase: 'preview', summary: { state: 'ready', statement_date: '2026-05-16', period_start: '2026-05-01', period_end: '2026-05-16', new_count: 2, closing_balance: '95.50', currency: 'USD' } }
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [reading], failed: [] })),
      http.get(`${API}/imports/412`, () => HttpResponse.json({ data: ready })),
    )
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Import' }))
    const dialog = within(screen.getByRole('dialog'))
    fireEvent.change(dialog.getByLabelText(/^Account/), { target: { value: String(fx.account1.id) } })
    expect(await dialog.findByRole('region', { name: 'Pending statements' })).toHaveTextContent('Reading…')
    await waitFor(() => expect(dialog.getByRole('button', { name: 'plan.pdf · Ready' })).toBeVisible(), { timeout: 6000 })
    expect(dialog.getByRole('button', { name: 'Import 1 statement' })).toBeEnabled()
  }, 10000)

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

describe('TransactionsPage choices that could not be read', () => {
  beforeEach(() => {
    resetStores()
  })

  it('names them once and reads them again', async () => {
    let down = true
    const unavailable = () => (down ? new HttpResponse(null, { status: 500 }) : undefined)
    server.use(
      http.get(`${API}/categories`, unavailable),
      http.get(`${API}/transactions/tags`, unavailable),
    )
    renderPage(<TransactionsPage />)
    const notice = (await screen.findByText('Couldn’t load your categories and your tags.')).closest('div')!
    down = false
    fireEvent.click(within(notice).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByText(/Couldn’t load/)).toBeNull())
    fireEvent.click(screen.getByRole('button', { name: 'Filters' }))
    const filters = within(screen.getByRole('dialog', { name: 'Filters' }))
    expect(filters.getByRole('option', { name: 'vacation (2)' })).toBeInTheDocument()
    fireEvent.click(filters.getByRole('button', { name: 'Category' }))
    const categories = within(screen.getByRole('listbox', { name: 'Category' }))
    expect(categories.getByRole('option', { name: 'All' })).toBeInTheDocument()
    expect(categories.getByRole('option', { name: 'Uncategorized' })).toBeInTheDocument()
    expect(categories.getByRole('option', { name: fx.categoryGroceries.name })).toBeInTheDocument()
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
    expect(screen.getByText('Pending')).toBeInTheDocument()
  })

  // What the AI is not sure about and what could be improved waits in
  // Organize; the button says how many.
  it('counts what waits in Organize and follows a category picked here', async () => {
    const row = { ...fx.transaction1, id: 72, description: 'OPEN CAFE', category_id: null, categorization_method: null }
    let unsettled = 3
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const count = new URL(request.url).searchParams.get('unsettled') === 'true'
        return HttpResponse.json(count ? { data: [], total: unsettled } : { data: [row], total: 1 })
      }),
      http.get(`${API}/organize/suggestions`, () => HttpResponse.json({ data: [improvement('rename:1')] })),
      http.patch(`${API}/transactions/72`, async () => {
        await delay(30)
        unsettled = 2
        return HttpResponse.json({ data: { ...row, category_id: 1, categorization_method: 'manual' } })
      }),
    )
    renderPage(<TransactionsPage />)
    expect(await screen.findByRole('button', { name: 'Organize transactions · 4' })).toBeInTheDocument()
    fireEvent.click(screen.getAllByRole('button', { name: 'Category for OPEN CAFE' })[0])
    fireEvent.click(within(screen.getByRole('listbox')).getByRole('option', { name: 'Groceries' }))
    expect(await screen.findByRole('button', { name: 'Organize transactions · 3' })).toBeInTheDocument()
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

    expect(screen.getAllByText('Not in spending')).toHaveLength(1)
    expect(rowFor('CARD PAYMENT')).toHaveTextContent('Not in spending')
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

    expect(rowFor('CORNER CAFE')).toHaveTextContent('Pending')
    expect(rowFor('POSTED GROCER')).not.toHaveTextContent('Pending')
    expect(openRow('CORNER CAFE')).toHaveTextContent('Your bank hasn’t posted this yet. Your edits will carry over when it posts.')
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
    expect(screen.queryByText('Hidden')).toBeNull()

    const drawer = openRow('ONE OFF')
    fireEvent.click(within(drawer).getByRole('button', { name: 'Hide ONE OFF' }))
    // The drawer stays open and follows the change.
    expect(await within(drawer).findByRole('button', { name: 'Unhide ONE OFF' })).toBeInTheDocument()
    expect(body).toEqual({ hidden: true })
    expect(rowFor('ONE OFF')).toHaveTextContent('Hidden')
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
    await screen.findAllByText('Not in spending')
    const hideAction = (label: string) => {
      const drawer = openRow(label)
      const name = within(drawer).queryByRole('button', { name: /hide /i })?.getAttribute('aria-label')
      fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))
      return name
    }
    expect(hideAction('CARD PAYMENT')).toBeUndefined()
    expect(hideAction('OLD HIDDEN LEG')).toBe('Unhide OLD HIDDEN LEG')
    expect(hideAction('GROCER')).toBe('Hide GROCER')
  })

  // ONB-01: an empty ledger with no filters is a first-run state with a next
  // step; with filters it offers a one-click way back to the full list.
  it('distinguishes an empty ledger from filters hiding everything', async () => {
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<TransactionsPage />)
    // The shared time starts on This month, so say which time is empty and
    // offer all time in one step.
    expect(await screen.findByText(/No transactions in /)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show all time' }))
    expect(sharedChoice(1)).toEqual({ key: 'all' })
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

// The search is always there; the other fields open on request, and each one
// in use has a chip that removes it (#518, #554).
describe('TransactionsPage filters (#518)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('opens the other fields on request, counts them and shows a removable chip for each', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(screen.getByRole('searchbox', { name: 'Search' })).toBeInTheDocument()
    expect(screen.queryByLabelText('Tag')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Filters' }))
    fireEvent.click(screen.getByRole('button', { name: 'Category' }))
    fireEvent.click(screen.getByRole('option', { name: 'Uncategorized' }))
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Filters' })).getByRole('button', { name: /^Show/ }))
    expect(screen.queryByRole('dialog', { name: 'Filters' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Filters · 1' })).toBeInTheDocument()

    fireEvent.click(within(screen.getByRole('list', { name: 'Active filters' })).getByRole('button', { name: /^Remove filter/ }))
    expect(screen.queryByRole('list', { name: 'Active filters' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Filters' })).toBeInTheDocument()
  })

  it('clears every filter at once', async () => {
    leftAt('transactions', 'tag=reimbursable&category_id=1')
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(within(screen.getByRole('list', { name: 'Active filters' })).getAllByRole('button')).toHaveLength(2)
    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    expect(screen.queryByRole('list', { name: 'Active filters' })).toBeNull()
    await waitFor(() => expect(useTransactionsStore.getState().filter.tag).toBeUndefined())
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
    fireEvent.click(screen.getByRole('button', { name: 'Filters · 1' }))
    expect(screen.getByLabelText('Tag')).toHaveValue('vacation')
    fireEvent.change(screen.getByLabelText('Tag'), { target: { value: '' } })
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Filters' })).getByRole('button', { name: /^Show/ }))
    await screen.findByText('GROCER')

    fireEvent.click(within(openRow('GROCER')).getByRole('button', { name: 'Edit details for GROCER' }))
    fireEvent.click(screen.getByRole('button', { name: 'Add tag Work trip' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    // Saving returns to the drawer.
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit details' })).toBeNull())
    expect(screen.getByRole('dialog', { name: 'Transaction GROCER' })).toBeInTheDocument()
    expect(patched).toEqual({ tags: ['Work trip'] })
  })
})

// #569: a row with a note is marked; the drawer shows the note.
describe('TransactionsPage notes (#569)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows the note in the drawer and edits it from there', async () => {
    const row = { ...fx.transaction1, id: 52, description: 'NOTE CAFE', notes: 'Coffee with Sam', tags: [] }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(await screen.findByText('Note: Coffee with Sam')).toBeInTheDocument()
    const drawer = openRow('NOTE CAFE')
    expect(within(drawer).getByText('Coffee with Sam')).toBeInTheDocument()
    fireEvent.click(within(drawer).getByRole('button', { name: 'Edit details for NOTE CAFE' }))
    expect(await screen.findByRole('dialog', { name: 'Edit details' })).toBeInTheDocument()
    expect(screen.getByLabelText('Notes')).toHaveValue('Coffee with Sam')
  })
})

// Everything that can be done with one transaction is in the drawer it opens.
describe('TransactionsPage drawer', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows what the bank said, offers every action and returns to the row', async () => {
    const row = { ...fx.transaction1, id: 51, description: 'SQ *CORNER 22', merchant_name: 'Corner Cafe', tags: [] }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findByText('Corner Cafe')
    const link = screen.getByRole('button', { name: 'Open SQ *CORNER 22' })
    link.focus()
    const drawer = openRow('SQ *CORNER 22')
    expect(within(drawer).getByText('SQ *CORNER 22')).toBeInTheDocument()
    for (const name of ['Original records for', 'Edit details for', 'Split', 'Create rule from', 'Hide', 'Delete']) {
      expect(within(drawer).getByRole('button', { name: `${name} SQ *CORNER 22` })).toBeInTheDocument()
    }

    // A dialog opens over the drawer and closes back to it.
    fireEvent.click(within(drawer).getByRole('button', { name: 'Edit details for SQ *CORNER 22' }))
    expect(screen.getByLabelText('Merchant')).toHaveValue('Corner Cafe')
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'Edit details' })).toBeNull()
    fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(link).toHaveFocus()
  })

  it('changes the category from the drawer too', async () => {
    const row = { ...bankRow, id: 52, description: 'DESK CAFE', category_id: null as number | null }
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })),
      http.patch(`${API}/transactions/52`, async ({ request }) => {
        Object.assign(row, await request.json())
        return HttpResponse.json({ data: row })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('DESK CAFE')
    const drawer = openRow('DESK CAFE')
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for DESK CAFE' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Groceries' }))
    await waitFor(() => expect(within(rowFor('DESK CAFE')).getByRole('button', { name: 'Category for DESK CAFE' })).toHaveTextContent('Groceries'))
  })

  it('says in the drawer what could not be saved from it', async () => {
    const row = { ...bankRow, id: 53, description: 'DESK CAFE' }
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })),
      http.patch(`${API}/transactions/53`, () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('DESK CAFE')
    const drawer = openRow('DESK CAFE')
    fireEvent.click(within(drawer).getByRole('button', { name: 'Hide DESK CAFE' }))
    expect(await within(drawer).findByRole('alert')).toHaveTextContent('boom')
    fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))
    expect(screen.getByRole('alert')).toHaveTextContent('boom')
  })
})

// #1117: a CSV row leads with its readable display name, keeps the raw bank
// description in the drawer, and a user rename still wins.
describe('TransactionsPage CSV display names (#1117)', () => {
  beforeEach(() => {
    resetStores()
  })

  const raw = 'ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING'
  const csvRow = {
    ...fx.transaction1,
    id: 61,
    source: 'csv' as const,
    description: raw,
    description_clean: 'Online Transfer To Savings 123456789 Ref 873412 Internet Banking',
    merchant_name: null as string | null,
    merchant_edited_at: null as string | null,
    csv_display_name: 'Savings transfer' as string | null,
  }

  it('names the platform a payment went through', async () => {
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({
      data: [{ ...csvRow, source: 'plaid', csv_display_name: null, merchant_name: 'Corner Cafe', paid_through: 'Market App' }], total: 1,
    })))
    renderPage(<TransactionsPage />)
    await screen.findByText('Corner Cafe')
    const drawer = openRow(raw)
    expect(within(drawer).getByText('Paid through').parentElement).toHaveTextContent('Market App')
  })

  it('shows the readable name, opens the raw bank description, and lets a user rename win', async () => {
    const patched: unknown[] = []
    const row = { ...csvRow }
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })),
      http.patch(`${API}/transactions/61`, async ({ request }) => {
        const body = (await request.json()) as { merchant_name?: string | null }
        patched.push(body)
        if (body.merchant_name !== undefined) {
          row.merchant_name = body.merchant_name?.trim() ? body.merchant_name.trim() : null
          row.merchant_edited_at = row.merchant_name ? '2026-07-02T00:00:00Z' : null
        }
        return HttpResponse.json({ data: row })
      }),
    )
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findByText('Savings transfer')
    expect(screen.queryByText(raw)).toBeNull()

    // The readable title opens a transaction whose details keep the raw bank
    // description under the original label.
    const drawer = openRow(raw)
    expect(within(drawer).getByRole('heading', { name: 'Savings transfer' })).toBeInTheDocument()
    expect(within(drawer).getByText('Bank description')).toBeInTheDocument()
    expect(within(drawer).getByText(raw)).toBeInTheDocument()
    // A rule made from this row matches the ledger text, not the AI title.
    fireEvent.click(within(drawer).getByRole('button', { name: `Create rule from ${raw}` }))
    expect(await screen.findByPlaceholderText('e.g. WHOLEFDS')).toHaveValue(csvRow.description_clean)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

    fireEvent.click(within(drawer).getByRole('button', { name: `Edit details for ${raw}` }))
    expect(await screen.findByRole('dialog', { name: 'Edit details' })).toBeInTheDocument()
    fireEvent.change(await screen.findByLabelText('Merchant'), { target: { value: 'Rainy day fund' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(within(rowFor(raw)).getByText('Rainy day fund')).toBeInTheDocument())
    expect(patched[0]).toMatchObject({ merchant_name: 'Rainy day fund' })
    expect(screen.queryByText('Savings transfer')).toBeNull()
    const updatedDrawer = screen.getByRole('dialog', { name: `Transaction ${raw}` })
    expect(within(updatedDrawer).getByRole('heading', { name: 'Rainy day fund' })).toBeInTheDocument()

    // Clearing the user's merchant name brings the readable CSV name back.
    fireEvent.click(within(updatedDrawer).getByRole('button', { name: `Edit details for ${raw}` }))
    fireEvent.change(await screen.findByLabelText('Merchant'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(within(rowFor(raw)).getByText('Savings transfer')).toBeInTheDocument())
    expect(within(screen.getByRole('dialog', { name: `Transaction ${raw}` })).getByRole('heading', { name: 'Savings transfer' })).toBeInTheDocument()
  })

  it('searches by readable name and by the original bank description', async () => {
    const payroll = {
      ...csvRow,
      id: 62,
      description: 'DEPOSIT FROM NORTHWIND PAYROLL TRACE 789654',
      description_clean: 'Deposit From Northwind Payroll Trace 789654',
      csv_display_name: 'Payroll from Northwind',
    }
    const rows = [csvRow, payroll]
    const searches: string[] = []
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const q = (new URL(request.url).searchParams.get('search') ?? '').toLowerCase()
        searches.push(q)
        const data = rows.filter((r) => !q || [r.description, r.description_clean, r.merchant_name, r.csv_display_name]
          .some((v) => (v ?? '').toLowerCase().includes(q)))
        return HttpResponse.json({ data, total: data.length })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('Savings transfer')
    await screen.findByText('Payroll from Northwind')
    const search = screen.getByRole('searchbox', { name: 'Search' })
    fireEvent.change(search, { target: { value: 'Payroll from Northwind' } })
    await waitFor(() => expect(screen.queryByText('Savings transfer')).toBeNull())
    expect(screen.getByText('Payroll from Northwind')).toBeInTheDocument()
    expect(searches).toContain('payroll from northwind')

    fireEvent.change(search, { target: { value: '873412' } })
    await waitFor(() => expect(screen.queryByText('Payroll from Northwind')).toBeNull())
    expect(screen.getByText('Savings transfer')).toBeInTheDocument()
    expect(searches).toContain('873412')
  })
})

function rowFor(label: string) {
  return screen.getByRole('button', { name: `Open ${label}`, hidden: true }).closest<HTMLElement>('[role=row]')!
}

function openRow(label: string) {
  fireEvent.click(screen.getByRole('button', { name: `Open ${label}` }))
  return screen.getByRole('dialog', { name: `Transaction ${label}` })
}

function startSelecting() {
  fireEvent.click(screen.getByRole('button', { name: 'Select', }))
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

    startSelecting()
    fireEvent.click(screen.getByLabelText(/select all \d+ selectable transactions on this page/i))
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

  it('says which other rows a category reached, and undoes them together', async () => {
    const { rows } = installBulkApi()
    server.use(
      http.patch(`${API}/transactions/:id`, async ({ request }) => {
        const { category_id } = (await request.json()) as { category_id: number }
        for (const t of rows) t.category_id = category_id
        return HttpResponse.json({ data: rows[0], followed: 2, receipt_id: 9 })
      }),
      http.post(`${API}/changes/9/undo`, () => {
        for (const t of rows) t.category_id = null
        return HttpResponse.json({ data: { restored: 3, kept: 0, kept_categories: 0 } })
      }),
    )
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Open SHOP 1' }))
    const drawer = await screen.findByRole('dialog', { name: 'Transaction SHOP 1' })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for SHOP 1' }))
    fireEvent.click(screen.getByRole('option', { name: 'Groceries' }))

    expect(await within(drawer).findByText('2 transactions from the same merchant changed too.')).toBeInTheDocument()
    fireEvent.click(within(drawer).getByRole('button', { name: 'Undo' }))
    expect(await within(drawer).findByText('Undone: 3 transactions restored.')).toBeInTheDocument()
    expect(rows.every((t) => t.category_id === null)).toBe(true)
  })

  it('offers the undo again when it failed', async () => {
    const { rows } = installBulkApi()
    server.use(http.post(`${API}/changes/:id/undo`, () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 }), { once: true }))
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')
    startSelecting()
    fireEvent.click(screen.getByLabelText(/select all \d+ selectable transactions on this page/i))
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

    startSelecting()
    fireEvent.click(screen.getAllByRole('checkbox', { name: /select shop 2/i })[0])
    let bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(within(bar).queryByRole('button', { name: /unhide/i })).not.toBeInTheDocument()
    fireEvent.click(within(bar).getByRole('button', { name: /^hide$/i }))
    expect(await screen.findByText('1 transaction hidden from spending and budgets.')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ ids: [2], hidden: true })

    startSelecting()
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

    startSelecting()
    fireEvent.click(screen.getAllByRole('checkbox', { name: /select shop 1/i })[0])
    let bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(within(bar).queryByRole('button', { name: /^hide$/i })).not.toBeInTheDocument()

    fireEvent.click(screen.getByLabelText(/select all \d+ selectable transactions on this page/i))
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
    startSelecting()
    fireEvent.click(screen.getByLabelText(/select all \d+ selectable transactions on this page/i))
    fireEvent.click(within(screen.getByRole('region', { name: 'Bulk actions' })).getByRole('button', { name: /^hide$/i }))
    await waitFor(() => expect(document.querySelector('.note-error')).not.toBeNull())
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
          ...(q.get('spending') === 'true' ? { spend_total: '123.45', spend_currency: 'USD', spend_complete: true } : {}),
        })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?spending=1&category_id=1&from=2026-10-01&to=2026-10-31')

    const banner = await screen.findByRole('region', { name: /spending drill-down/i })
    await waitFor(() => expect(within(banner).getByText(/Groceries/)).toBeInTheDocument())
    expect(within(banner).getByTestId('spend-total')).toHaveTextContent('$123.45')
    const last = seen[seen.length - 1]
    expect(last.get('spending')).toBe('true')
    expect(last.get('category_id')).toBe('1')
    expect(last.get('from')).toBe('2026-10-01')
    expect(last.get('to')).toBe('2026-10-31')

    fireEvent.click(within(banner).getByRole('button', { name: /show all transactions/i }))
    await waitFor(() => expect(screen.queryByRole('region', { name: /spending drill-down/i })).not.toBeInTheDocument())
    const month = periodOf({ key: 'month' }, todayISO())
    await waitFor(() => {
      const q = seen[seen.length - 1]
      expect(q.get('spending')).toBeNull()
      expect(q.get('category_id')).toBeNull()
      expect(q.get('from')).toBe(month.from)
      expect(q.get('to')).toBe(dayBefore(month.to))
    })
  })

  it('shows the total in the source currency and marks a partial total', async () => {
    const seen: URLSearchParams[] = []
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        if (!q.has('unsettled')) seen.push(q)
        return HttpResponse.json({
          data: fx.transactions,
          total: fx.transactions.length,
          ...(q.get('spending') === 'true' ? { spend_total: '520', spend_currency: 'CAD', spend_complete: false } : {}),
        })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?spending=1&category_id=1&from=2026-10-01&to=2026-10-31&currency=CAD')

    const banner = await screen.findByRole('region', { name: /spending drill-down/i })
    await waitFor(() => expect(within(banner).getByTestId('spend-total')).toHaveTextContent('CA$520.00'))
    expect(within(banner).getByText(/partial totals/i)).toBeInTheDocument()
    const last = seen[seen.length - 1]
    expect(last.get('currency')).toBe('CAD')

    fireEvent.click(within(banner).getByRole('button', { name: /show all transactions/i }))
    await waitFor(() => expect(screen.queryByRole('region', { name: /spending drill-down/i })).not.toBeInTheDocument())
    await waitFor(() => {
      const q = seen[seen.length - 1]
      expect(q.get('currency')).toBeNull()
      expect(q.get('spending')).toBeNull()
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

  it('finds the drill-down again after a visit to the plain list', async () => {
    const produce = { ...fx.categoryGroceries, id: 7, parent_id: 1, name: 'Produce', slug: 'produce', is_system: false }
    let asked = ''
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...fx.categories, produce], total: 3 })),
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        if (!q.has('unsettled')) asked = ['spending', 'category_id', 'subcategory_ids', 'from', 'to', 'search', 'tag'].map((k) => q.get(k) ?? '').join(' ')
        return HttpResponse.json({ data: [{ ...fx.transaction1, tags: ['weekly'] }], total: 1, spend_total: '20' })
      }),
    )
    // The user's own list has a filter too, and neither takes the other's.
    leftAt('transactions', 'search=rent')
    const drill = '/transactions?spending=1&category_id=1&subcategory_ids=7&from=2026-10-01&to=2026-10-31'
    function Around() {
      const { pathname, search } = useLocation()
      const navigate = useNavigate()
      return <><output data-testid="address">{pathname + search}</output><Link to="/transactions">Plain list</Link><button onClick={() => void navigate(-1)}>Browser back</button></>
    }
    renderPage(<><Around /><TransactionsPage /></>, drill)
    await waitFor(() => expect(asked).toBe('true 1 7 2026-10-01 2026-10-31  '))
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'tea' } })
    fireEvent.click((await screen.findAllByRole('button', { name: 'Show transactions tagged weekly' }))[0])
    await waitFor(() => expect(asked).toBe('true 1 7 2026-10-01 2026-10-31 tea weekly'))

    const month = periodOf({ key: 'month' }, todayISO())
    fireEvent.click(screen.getByRole('link', { name: 'Plain list' }))
    await waitFor(() => expect(asked).toBe(['', '', '', month.from, dayBefore(month.to), 'rent', ''].join(' ')))
    fireEvent.click(screen.getByRole('button', { name: 'Browser back' }))
    await waitFor(() => expect(asked).toBe('true 1 7 2026-10-01 2026-10-31 tea weekly'))
    expect(screen.getByRole('searchbox')).toHaveValue('tea')
    expect(screen.getByRole('button', { name: /remove filter Tag: weekly/i })).toBeInTheDocument()
    expect(screen.getByTestId('address').textContent).toContain(drill)
    expect(within(screen.getByRole('region', { name: /spending drill-down/i })).getByText('Groceries (incl. Produce)')).toBeInTheDocument()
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

    // Buttons keep the bank string in their names, so they stay the same when
    // the merchant is renamed.
    const name = (label: string) => rowFor(label).querySelector('.font-semibold')
    expect(name('QAEDIT SQ *BLUE BTL 0415')).toHaveTextContent('Blue Bottle')
    expect(name('TST* CORNER 22')).toHaveTextContent('Corner Bakery')
    expect(name('ACH DEPOSIT 991')).toHaveTextContent('ACH DEPOSIT 991')
    // The bank string itself is in the drawer.
    expect(screen.queryByText('TST* CORNER 22')).toBeNull()
    expect(openRow('TST* CORNER 22')).toHaveTextContent('TST* CORNER 22')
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
    leftAt('transactions', 'account_id=1')
    render(
      <MemoryRouter initialEntries={['/transactions?account_id=3']}>
        <TransactionsPage />
        <LocationProbe />
      </MemoryRouter>,
    )
    const header = await screen.findByRole('region', { name: 'Account QAM Card' })
    expect(within(header).getByLabelText('Account balance')).toHaveTextContent(/^−\$12,341\.70$/)
    expect(within(header).getByRole('link', { name: 'Reconciliation' })).toHaveAttribute('href', '/accounts/3/reconciliation')
    // A credit card is a manual cash-style account: its balance can be updated.
    expect(within(header).getByRole('button', { name: 'Update balance' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Filters · 1' }))
    expect(screen.getByRole('combobox', { name: 'Account' })).toHaveValue('3')
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Filters' })).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(useTransactionsStore.getState().filter.account_id).toBe(3))
    expect(seen).toContain('3')
    await waitFor(() => expect(useTransactionsStore.getState().transactions.every((t) => t.account_id === 3)).toBe(true))

    // Clearing the account drops the parameter and the header.
    fireEvent.click(within(header).getByRole('button', { name: 'All accounts' }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/transactions$/))
    expect(screen.queryByRole('region', { name: 'Account QAM Card' })).toBeNull()
    await waitFor(() => expect(useTransactionsStore.getState().filter.account_id).toBeUndefined())
  })

  it('opens with the account it was left with', async () => {
    leftAt('transactions', 'account_id=1')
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
    // A row no longer repeats the account name.
    expect(within(screen.getByRole('table')).queryByText(/QAM Card/)).toBeNull()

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
    fireEvent.click(within(openRow('SYNCED CAFE')).getByRole('button', { name: 'Delete SYNCED CAFE' }))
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
    expect(await screen.findByText(/No transactions in /)).toBeInTheDocument()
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
    keepSharedTime(1, { key: 'custom', from: '2026-01-01', to: '2026-02-01' })
    leftAt('transactions', 'search=Fixture')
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
})

// #708: a write that empties the current page (the sole row on page 2 of
// 51) must land the user on a real page of what still matches, not on an
// empty page that has no Prev.
describe('TransactionsPage stale page after a shrinking write (#708)', () => {
  beforeEach(() => {
    resetStores()
  })

  // 51 uncategorized rows, listed under the filters given.
  async function openPage2(filter: string) {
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
    leftAt('transactions', filter)
    renderPage(<TransactionsPage />)
    await screen.findByText('51 transactions')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Pagination' })).getByRole('button', { name: 'Next' }))
    await screen.findByText('PAGED 51')
    await waitFor(() => expect(screen.queryByText('PAGED 1')).not.toBeInTheDocument())
    return listCalls
  }

  it('returns to the previous page after deleting its only successor, with the search kept', async () => {
    const listCalls = await openPage2('search=PAGED')
    fireEvent.click(within(openRow('PAGED 51')).getByRole('button', { name: 'Delete PAGED 51' }))
    fireEvent.click(within(await screen.findByRole('dialog', { name: /delete/i })).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByText('PAGED 1')).toBeVisible()
    // 50 fit on one page now: #702's no-pager presentation at a valid page.
    expect(screen.queryByRole('navigation', { name: 'Pagination' })).not.toBeInTheDocument()
    expect(listCalls.at(-1)?.get('search')).toBe('PAGED')
    expect(listCalls.at(-1)?.get('offset')).toBe('0')
  })

  it('a bulk edit that empties page 2 steps back to a real page', async () => {
    await openPage2('category_id=null')
    startSelecting()
    fireEvent.click(screen.getByLabelText(/select all \d+ selectable transactions on this page/i))
    fireEvent.click(within(screen.getByRole('region', { name: 'Bulk actions' })).getByRole('button', { name: 'Set category for selected' }))
    fireEvent.click(within(screen.getByRole('listbox')).getByRole('option', { name: 'Groceries' }))
    expect(await screen.findByText('PAGED 1')).toBeInTheDocument()
    expect(screen.getByText('50 transactions')).toBeInTheDocument()
  })
})

describe('TransactionsPage for the next user of the tab', () => {
  beforeEach(() => {
    resetStores()
  })

  it.each([
    ['the own list', '/transactions'],
    ['a spending drill-down', '/transactions?spending=1'],
  ])('shows nothing of the last user in %s, also when the server fails', async (_, address) => {
    const searches: (string | null)[] = []
    let down = false
    server.use(http.get(`${API}/transactions`, ({ request }) => {
      searches.push(new URL(request.url).searchParams.get('search'))
      return down
        ? new HttpResponse(null, { status: 500 })
        : HttpResponse.json({ data: [{ ...bankRow, description: 'PRIVATE ROW' }], total: 1 })
    }))
    const first = renderPage(<TransactionsPage />, address)
    expect(await screen.findByText('PRIVATE ROW')).toBeVisible()
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search' }), { target: { value: 'private' } })
    await waitFor(() => expect(searches).toContain('private'))
    first.unmount()

    useAuthStore.setState({ user: null })
    useAuthStore.setState({ user: { id: 2, is_admin: false } })
    searches.length = 0
    down = true
    // Both pages stand on the router's first history entry, as they do after a
    // browser Back.
    renderPage(<TransactionsPage />, address)
    await waitFor(() => expect(document.querySelector('.note-error')).not.toBeNull())
    expect(screen.queryByText('PRIVATE ROW')).toBeNull()
    expect(searches.every((search) => search === null)).toBe(true)
  })
})
