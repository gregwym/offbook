import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { useTransactionsStore } from '../store/transactionsStore'
import type { Transaction } from '../types/transaction'
import { AccountActivityPage } from './AccountActivityPage'
import { TransactionsPage } from './TransactionsPage'

const API = '/api/v1'
const checking = { ...fx.account1, id: 1, name: 'Checking' }
const brokerage = { ...fx.account1, id: 2, name: 'Brokerage', account_type: 'investment' as const, positions: [] }
const demo = { ...fx.assetUSD, id: 2, kind: 'equity' as const, symbol: 'DEMO', display_name: 'Demo', precision: 4 }
const groceries = { ...fx.categoryGroceries, id: 1, name: 'Groceries' }
const sells = { ...fx.categoryGroceries, id: 4, name: 'Investment Sells', slug: 'investment-sells' }

function flow(id: number, description: string, extra: Partial<Transaction> = {}): Transaction {
  return {
    ...fx.transaction1,
    id,
    account_id: checking.id,
    asset_id: fx.assetUSD.id,
    kind: 'flow',
    description,
    description_clean: null,
    merchant_name: null,
    csv_display_name: null,
    category_id: groceries.id,
    amount: '-12.34',
    transaction_date: '2026-11-01',
    transfer_pair_id: null,
    ...extra,
  }
}

// Both legs carry the same bank description in this synthetic trade.
function sellPair(id: number, description: string): Transaction[] {
  return [
    {
      ...flow(id, description),
      account_id: brokerage.id,
      asset_id: demo.id,
      kind: 'trade_leg',
      category_id: sells.id,
      amount: '-2',
      transaction_date: '2026-11-02',
      transfer_pair_id: id + 1,
      source: 'plaid',
    },
    {
      ...flow(id + 1, description),
      account_id: brokerage.id,
      asset_id: fx.assetUSD.id,
      kind: 'trade_leg',
      category_id: sells.id,
      amount: '100',
      transaction_date: '2026-11-02',
      transfer_pair_id: id,
      source: 'plaid',
    },
  ]
}

// jsdom has no layout. Model a desktop row title so the real measurement path
// decides whether a hit is visible: 320px wide, 10px per character, 16px
// reserved for the ellipsis when the title overflows.
function installTitleLayout() {
  const isTitle = (el: Element | null): el is HTMLElement =>
    el instanceof HTMLElement && el.classList.contains('truncate') && el.classList.contains('font-semibold')
  const ownClientWidth = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth')
  const ownScrollWidth = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollWidth')
  const originalRect = HTMLElement.prototype.getBoundingClientRect
  const originalRangeRect = Range.prototype.getBoundingClientRect

  Object.defineProperty(HTMLElement.prototype, 'clientWidth', {
    configurable: true,
    get(this: HTMLElement) { return isTitle(this) ? 320 : 0 },
  })
  Object.defineProperty(HTMLElement.prototype, 'scrollWidth', {
    configurable: true,
    get(this: HTMLElement) { return isTitle(this) ? (this.textContent?.length ?? 0) * 10 : 0 },
  })
  HTMLElement.prototype.getBoundingClientRect = function (this: HTMLElement) {
    if (isTitle(this)) {
      return { left: 0, right: 320, top: 0, bottom: 20, width: 320, height: 20, x: 0, y: 0, toJSON: () => ({}) } as DOMRect
    }
    return originalRect.call(this)
  }
  Range.prototype.getBoundingClientRect = function (this: Range) {
    const parent = this.startContainer.parentElement
    if (!isTitle(parent)) return originalRangeRect.call(this)
    const left = this.startOffset * 10
    const right = this.endOffset * 10
    return { left, right, top: 0, bottom: 16, width: right - left, height: 16, x: left, y: 0, toJSON: () => ({}) } as DOMRect
  }
  return () => {
    if (ownClientWidth) Object.defineProperty(HTMLElement.prototype, 'clientWidth', ownClientWidth)
    else Reflect.deleteProperty(HTMLElement.prototype, 'clientWidth')
    if (ownScrollWidth) Object.defineProperty(HTMLElement.prototype, 'scrollWidth', ownScrollWidth)
    else Reflect.deleteProperty(HTMLElement.prototype, 'scrollWidth')
    HTMLElement.prototype.getBoundingClientRect = originalRect
    Range.prototype.getBoundingClientRect = originalRangeRect
  }
}

let restoreTitleLayout: (() => void) | undefined
beforeAll(() => { restoreTitleLayout = installTitleLayout() })
afterAll(() => { restoreTitleLayout?.() })

type ApiOptions = {
  intercept?: (search: string, params: URLSearchParams) => Promise<{ status?: number } | void> | { status?: number } | void
}

function installApi(rows: Transaction[], options: ApiOptions = {}) {
  const lists: URLSearchParams[] = []
  const bulkBodies: { ids: number[]; category_id?: number }[] = []
  server.use(
    http.get(`${API}/accounts`, () => HttpResponse.json({ data: [checking, brokerage], total: 2 })),
    http.get(`${API}/categories`, () => HttpResponse.json({ data: [groceries, sells], total: 2 })),
    http.get(`${API}/assets`, () => HttpResponse.json({ data: [fx.assetUSD, demo], total: 2 })),
    http.get(`${API}/transactions`, async ({ request }) => {
      const q = new URL(request.url).searchParams
      if (q.has('unsettled')) return HttpResponse.json({ data: [], total: 0 })
      lists.push(q)
      const rawSearch = q.get('search') ?? ''
      const result = await options.intercept?.(rawSearch, q)
      if (result?.status) return HttpResponse.json({ error: 'list failed' }, { status: result.status })
      const search = rawSearch.toLowerCase()
      const category = q.get('category_id')
      const assetID = q.get('asset_id')
      const from = q.get('from')
      const to = q.get('to')
      const matched = rows.filter((t) => {
        if (search && ![t.description, t.merchant_name, t.csv_display_name].some((value) => (value ?? '').toLowerCase().includes(search))) return false
        if (category === 'null' && t.category_id != null) return false
        if (category && category !== 'null' && String(t.category_id ?? '') !== category) return false
        if (assetID && String(t.asset_id) !== assetID) return false
        if (from && t.transaction_date < from) return false
        if (to && t.transaction_date > to) return false
        return true
      })
      const activityKey = (t: Transaction) =>
        t.kind === 'trade_leg' && t.transfer_pair_id != null ? Math.max(t.id, t.transfer_pair_id) : t.id
      // The server counts activities and returns every leg of each matching one.
      const groups = new Map<number, Transaction[]>()
      for (const t of matched) {
        const key = activityKey(t)
        groups.set(key, [...(groups.get(key) ?? []), t])
      }
      const offset = Number(q.get('offset') ?? 0)
      const limit = Number(q.get('limit') ?? 50)
      const byID = new Map(rows.map((t) => [t.id, t]))
      const scopedAsset = q.has('asset_id')
      const page = [...groups.values()].slice(offset, offset + limit).flat().map((t) => {
        // Only a scoped asset list attaches its partner; a search matching one
        // leg returns just that leg.
        const partner = scopedAsset && t.kind === 'trade_leg' && t.transfer_pair_id != null ? byID.get(t.transfer_pair_id) : undefined
        return partner ? { ...t, trade_partner: partner } : t
      })
      return HttpResponse.json({ data: page, total: groups.size })
    }),
    http.post(`${API}/transactions/bulk-edit`, async ({ request }) => {
      const body = await request.json() as { ids: number[]; category_id?: number }
      bulkBodies.push(body)
      return HttpResponse.json({ data: { updated: body.ids.length, skipped_split: 0, receipt_id: 1 } })
    }),
  )
  return { lists, bulkBodies }
}

function rowByOpen(label: string) {
  return screen.getByRole('button', { name: `Open ${label}` }).closest<HTMLElement>('[role="row"]')!
}

function snippetsIn(row: HTMLElement) {
  return Array.from(row.querySelectorAll<HTMLElement>('[data-search-match]')).map((el) => el.textContent ?? '')
}

function startSelecting() {
  fireEvent.click(screen.getByRole('button', { name: 'Select' }))
}

function setGroceries(bar: HTMLElement) {
  fireEvent.click(within(bar).getByRole('button', { name: 'Set category for selected' }))
  fireEvent.click(within(screen.getByRole('listbox', { name: 'Set category for selected' })).getByRole('option', { name: 'Groceries' }))
}

describe('TransactionsPage search match reasons', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows the hit on hidden originals, long titles and both trade legs once', async () => {
    const pair = sellPair(701, 'Sale of remaining DEMO shares from award settlement')
    const rows: Transaction[] = [
      ...pair,
      flow(711, 'Example award settlement'),
      flow(712, 'BANK ORIGINAL from award settlement ref 99', {
        merchant_name: 'Renamed Merchant',
        description_clean: 'Cleaned merchant',
        notes: 'unrelated note',
      }),
      flow(713, 'RAW CSV award settlement tail', {
        csv_display_name: 'Readable CSV Label',
        description_clean: 'Cleaned CSV',
        notes: 'another unrelated note',
      }),
      flow(714, 'unrelated groceries', {
        merchant_name: 'Example long ordinary merchant title with many extra words before award settlement',
      }),
    ]
    installApi(rows)
    useTransactionsStore.setState({ filter: { search: 'award settlement' } })
    renderPage(<TransactionsPage />)

    const sell = (await screen.findByRole('button', { name: 'Open Sell DEMO' })).closest<HTMLElement>('[role="row"]')!
    // Buy/sell title, quantity, amount and date stay in place.
    expect(sell).toHaveTextContent('Sell DEMO')
    expect(sell).toHaveTextContent('−2 DEMO')
    expect(sell).toHaveTextContent('+$100.00')
    expect(sell.querySelector('time')).toHaveAttribute('dateTime', '2026-11-02')
    // Both legs have the same description, so its snippet appears once.
    expect(snippetsIn(sell)).toHaveLength(1)
    expect(snippetsIn(sell)[0]).toContain('award settlement')

    const visible = rowByOpen('Example award settlement')
    expect(visible).toHaveTextContent('Example award settlement')
    expect(snippetsIn(visible)).toEqual([])

    const renamed = rowByOpen('BANK ORIGINAL from award settlement ref 99')
    expect(renamed).toHaveTextContent('Renamed Merchant')
    expect(snippetsIn(renamed)).toHaveLength(1)
    expect(snippetsIn(renamed)[0]).toContain('award settlement')
    expect(snippetsIn(renamed)[0]).not.toContain('unrelated note')

    const csv = rowByOpen('RAW CSV award settlement tail')
    expect(csv).toHaveTextContent('Readable CSV Label')
    expect(snippetsIn(csv)).toHaveLength(1)
    expect(snippetsIn(csv)[0]).toContain('award settlement')
    expect(snippetsIn(csv)[0]).not.toContain('another unrelated note')

    const longTitle = rowByOpen('unrelated groceries')
    expect(snippetsIn(longTitle)).toHaveLength(1)
    expect(snippetsIn(longTitle)[0]).toContain('award settlement')
    expect(snippetsIn(longTitle)[0]).not.toContain('unrelated groceries')
  })

  it('does not repeat a hit in a full title that fits its row', async () => {
    installApi([
      flow(831, 'unrelated groceries', { merchant_name: 'Monthly subscription renewal' }),
    ])
    useTransactionsStore.setState({ filter: { search: 'renewal' } })
    renderPage(<TransactionsPage />)

    const row = await screen.findByRole('row', { name: /Monthly subscription renewal/ })
    expect(row).toHaveTextContent('Monthly subscription renewal')
    expect(snippetsIn(row)).toEqual([])
  })

  it('switches snippets with the applied search and restores plain rows when cleared', async () => {
    const rows = [
      flow(801, 'Quarterly posting from award settlement'),
      flow(802, 'Annual posting from escrow release'),
    ]
    installApi(rows)
    renderPage(<TransactionsPage />)
    const search = await screen.findByRole('searchbox', { name: 'Search' })
    await screen.findByText('Quarterly posting from award settlement')
    expect(document.querySelectorAll('[data-search-match]')).toHaveLength(0)

    fireEvent.change(search, { target: { value: 'award settlement' } })
    await waitFor(() => expect(screen.queryByText('Annual posting from escrow release')).toBeNull())
    const award = rowByOpen('Quarterly posting from award settlement')
    expect(snippetsIn(award)).toHaveLength(1)
    expect(snippetsIn(award)[0]).toContain('award settlement')
    expect(snippetsIn(award)[0]).not.toContain('escrow release')

    fireEvent.change(search, { target: { value: 'escrow release' } })
    // Before the debounce applies the new term, the old results keep their old reason.
    expect(snippetsIn(award)).toHaveLength(1)
    expect(snippetsIn(award)[0]).toContain('award settlement')
    await waitFor(() => expect(screen.queryByText('Quarterly posting from award settlement')).toBeNull())
    const escrow = rowByOpen('Annual posting from escrow release')
    expect(snippetsIn(escrow)).toHaveLength(1)
    expect(snippetsIn(escrow)[0]).toContain('escrow release')
    expect(snippetsIn(escrow)[0]).not.toContain('award settlement')

    fireEvent.change(search, { target: { value: '' } })
    await waitFor(() => expect(screen.getByText('Quarterly posting from award settlement')).toBeVisible())
    expect(screen.getByText('Annual posting from escrow release')).toBeVisible()
    expect(document.querySelectorAll('[data-search-match]')).toHaveLength(0)
  })

  it('keeps the old snippets while the next search is loading, and after that request fails', async () => {
    let releaseNarrow!: () => void
    const narrowGate = new Promise<void>((resolve) => { releaseNarrow = resolve })
    let narrowed = false
    const release = () => { if (!narrowed) { narrowed = true; releaseNarrow() } }
    const rows = [
      flow(821, 'Quarterly hidden original award settlement'),
      flow(822, 'Annual hidden original escrow release'),
    ]
    const api = installApi(rows, {
      intercept: async (search) => {
        if (search === 'escrow release') await narrowGate
        if (search === 'broken') return { status: 500 }
      },
    })
    useTransactionsStore.setState({ filter: { search: 'award settlement' } })
    renderPage(<TransactionsPage />)

    const oldRow = await screen.findByRole('row', { name: /Quarterly hidden original award settlement/ })
    expect(snippetsIn(oldRow)).toHaveLength(1)
    expect(snippetsIn(oldRow)[0]).toContain('award settlement')

    try {
      const search = screen.getByRole('searchbox', { name: 'Search' })
      fireEvent.change(search, { target: { value: 'escrow release' } })
      await waitFor(() => expect(api.lists.some((q) => q.get('search') === 'escrow release')).toBe(true))
      // The request is in flight and the old result is still on screen, so its
      // reason still quotes the term that produced it.
      expect(screen.getByRole('row', { name: /Quarterly hidden original award settlement/ })).toBeInTheDocument()
      expect(snippetsIn(rowByOpen('Quarterly hidden original award settlement'))).toHaveLength(1)
      expect(snippetsIn(rowByOpen('Quarterly hidden original award settlement'))[0]).toContain('award settlement')

      release()
      await waitFor(() => expect(screen.queryByRole('row', { name: /Quarterly hidden original award settlement/ })).toBeNull())
      const newRow = rowByOpen('Annual hidden original escrow release')
      expect(snippetsIn(newRow)).toHaveLength(1)
      expect(snippetsIn(newRow)[0]).toContain('escrow release')
      expect(snippetsIn(newRow)[0]).not.toContain('award settlement')

      fireEvent.change(search, { target: { value: 'broken' } })
      await waitFor(() => expect(api.lists.some((q) => q.get('search') === 'broken')).toBe(true))
      await screen.findByRole('alert')
      // A failed request leaves the previous rows and their own reason in place.
      expect(screen.getByRole('row', { name: /Annual hidden original escrow release/ })).toBeInTheDocument()
      expect(snippetsIn(rowByOpen('Annual hidden original escrow release'))).toHaveLength(1)
      expect(snippetsIn(rowByOpen('Annual hidden original escrow release'))[0]).toContain('escrow release')
      expect(snippetsIn(rowByOpen('Annual hidden original escrow release'))[0]).not.toContain('broken')
    } finally {
      release()
    }
  })
})

describe('TransactionsPage search selection scope', () => {
  beforeEach(() => {
    resetStores()
  })

  it('counts only selectable flows on a mixed page, shows mixed state, and submits only checked rows', async () => {
    const rows: Transaction[] = [
      ...Array.from({ length: 7 }, (_, i) => sellPair(701 + i * 2, 'Sale of remaining DEMO shares from award release')).flat(),
      ...Array.from({ length: 30 }, (_, i) => flow(801 + i, `DEMO award release ${String(i + 1).padStart(2, '0')}`)),
    ]
    const api = installApi(rows)
    useTransactionsStore.setState({ filter: { search: 'award release' } })
    renderPage(<TransactionsPage />)

    await screen.findByText('DEMO award release 01')
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Open Sell DEMO' })).toHaveLength(7))
    expect(screen.getByText('37 transactions')).toBeInTheDocument()
    expect(document.querySelectorAll('[data-search-match]')).toHaveLength(7)
    for (const sell of screen.getAllByRole('row').filter((row) => row.textContent?.includes('Sell DEMO'))) {
      expect(snippetsIn(sell)).toHaveLength(1)
      expect(snippetsIn(sell)[0]).toContain('award release')
    }

    startSelecting()
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(bar).toHaveTextContent('0 selected of 30 selectable on this page')
    expect(within(bar).queryByRole('button', { name: 'Set category for selected' })).toBeNull()
    const all = screen.getByRole('checkbox', { name: 'Select all 30 selectable transactions on this page' })
    expect(all).not.toBeChecked()
    expect(all).not.toBePartiallyChecked()
    // Only the 30 flows get boxes: paired trades are not drawn as empty boxes.
    expect(screen.getAllByRole('checkbox')).toHaveLength(31)
    expect(screen.queryByRole('checkbox', { name: 'Select Sell DEMO' })).toBeNull()
    for (const sell of screen.getAllByRole('row').filter((row) => row.textContent?.includes('Sell DEMO'))) {
      expect(within(sell).queryByRole('checkbox')).toBeNull()
    }

    fireEvent.click(all)
    expect(all).toBeChecked()
    expect(bar).toHaveTextContent('30 selected of 30 selectable on this page')
    expect(screen.getByRole('checkbox', { name: 'Select DEMO award release 01' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Select DEMO award release 30' })).toBeChecked()

    fireEvent.click(screen.getByRole('checkbox', { name: 'Select DEMO award release 01' }))
    expect(bar).toHaveTextContent('29 selected of 30 selectable on this page')
    expect(all).toBePartiallyChecked()
    expect(all).not.toBeChecked()

    fireEvent.click(all)
    expect(all).toBeChecked()
    expect(bar).toHaveTextContent('30 selected of 30 selectable on this page')

    // Leave one row unchecked, then apply one edit: only the 29 flows go out.
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select DEMO award release 30' }))
    expect(bar).toHaveTextContent('29 selected of 30 selectable on this page')
    setGroceries(bar)
    await waitFor(() => expect(api.bulkBodies).toHaveLength(1))
    expect(api.bulkBodies[0].ids).toEqual(Array.from({ length: 29 }, (_, i) => 801 + i))
    expect(api.bulkBodies[0].ids).not.toContain(830)
    expect(api.bulkBodies[0].ids.some((id) => id >= 701 && id <= 714)).toBe(false)
    await screen.findByText('29 transactions moved to Groceries.')
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByRole('region', { name: 'Bulk actions' })).toBeNull()
  })

  it('leaves no old text or selection after narrowing, clearing or changing page', async () => {
    const rows: Transaction[] = [
      ...Array.from({ length: 55 }, (_, i) => flow(1001 + i, `Scope row ${String(i + 1).padStart(2, '0')}`)),
      flow(1099, 'HIDDEN ORIGINAL target phrase', { kind: 'adjustment', merchant_name: 'Renamed row' }),
    ]
    const api = installApi(rows)
    useTransactionsStore.setState({ filter: { search: 'scope' } })
    renderPage(<TransactionsPage />)

    await screen.findByText('Scope row 01')
    expect(screen.getAllByRole('row')).toHaveLength(51)
    expect(document.querySelectorAll('[data-search-match]')).toHaveLength(0)

    startSelecting()
    let bar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all 50 selectable transactions on this page' }))
    expect(bar).toHaveTextContent('50 selected of 50 selectable on this page')

    // Narrowing the search starts a fresh result page and drops the old selection.
    const search = screen.getByRole('searchbox', { name: 'Search' })
    fireEvent.change(search, { target: { value: 'Scope row 01' } })
    await waitFor(() => expect(screen.queryByText('Scope row 02')).toBeNull())
    expect(screen.getByText('Scope row 01')).toBeVisible()
    expect(screen.queryByRole('region', { name: 'Bulk actions' })).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()

    startSelecting()
    bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(bar).toHaveTextContent('0 selected of 1 selectable on this page')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Scope row 01' }))
    setGroceries(bar)
    await waitFor(() => expect(api.bulkBodies).toHaveLength(1))
    expect(api.bulkBodies[0].ids).toEqual([1001])
    expect(api.bulkBodies[0].ids.some((id) => id >= 1002)).toBe(false)

    // Clearing restores the ordinary rows with no match snippets or old selection.
    fireEvent.change(search, { target: { value: '' } })
    await waitFor(() => expect(screen.getAllByRole('row')).toHaveLength(51))
    expect(screen.getByText('Scope row 02')).toBeVisible()
    expect(document.querySelectorAll('[data-search-match]')).toHaveLength(0)
    expect(screen.queryByRole('checkbox')).toBeNull()

    startSelecting()
    bar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all 50 selectable transactions on this page' }))
    expect(bar).toHaveTextContent('50 selected of 50 selectable on this page')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Pagination' })).getByRole('button', { name: 'Next' }))
    await screen.findByText('Scope row 51')
    expect(screen.queryByText('Scope row 01')).toBeNull()
    expect(screen.queryByRole('region', { name: 'Bulk actions' })).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()

    startSelecting()
    bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(bar).toHaveTextContent('0 selected of 5 selectable on this page')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all 5 selectable transactions on this page' }))
    expect(bar).toHaveTextContent('5 selected of 5 selectable on this page')
    setGroceries(bar)
    await waitFor(() => expect(api.bulkBodies).toHaveLength(2))
    expect(api.bulkBodies[1].ids).toEqual([1051, 1052, 1053, 1054, 1055])
    expect(api.bulkBodies[1].ids.some((id) => id <= 1050)).toBe(false)
  })
})

describe('TransactionsPage search in reused account and holdings lists', () => {
  beforeEach(() => {
    resetStores()
  })

  it('keeps the match reason in account and asset lists and removes bulk entry on a trade-only result', async () => {
    const rows: Transaction[] = [
      ...sellPair(901, 'Sale of remaining DEMO shares from award release'),
      ...sellPair(903, 'Sale of remaining DEMO shares from award release'),
      flow(911, 'DEMO award release savings', { transaction_date: '2026-11-01' }),
      flow(912, 'DEMO award release checking', { transaction_date: '2026-11-01' }),
    ]
    installApi(rows)
    const portfolio = {
      ...brokerage,
      positions: [{ asset_id: demo.id, symbol: 'DEMO', kind: 'equity' as const, quantity: '2', value: '200' }],
    }
    server.use(http.get(`${API}/accounts/:id`, () => HttpResponse.json({ data: portfolio })))

    const accountView = render(
      <MemoryRouter initialEntries={['/accounts/2']}>
        <Routes>
          <Route path="/accounts/:id" element={<AccountActivityPage view="transactions" />} />
        </Routes>
      </MemoryRouter>,
    )
    const accountSearch = await screen.findByRole('searchbox', { name: 'Search' })
    fireEvent.change(accountSearch, { target: { value: 'award release' } })
    await waitFor(() => expect(document.querySelectorAll('[data-search-match]')).toHaveLength(2))
    expect(screen.getAllByRole('button', { name: 'Open Sell DEMO' })).toHaveLength(2)
    expect(screen.getByRole('button', { name: 'Select' })).toBeInTheDocument()
    for (const sell of screen.getAllByRole('row').filter((row) => row.textContent?.includes('Sell DEMO'))) {
      expect(snippetsIn(sell)).toHaveLength(1)
      expect(snippetsIn(sell)[0]).toContain('award release')
    }

    // Adding a date filter leaves only the paired trades: snippets stay, bulk entry goes.
    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-11-02' } })
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Filters' })).getByRole('button', { name: /^Show/ }))
    await waitFor(() => expect(screen.queryByText('DEMO award release savings')).toBeNull())
    expect(screen.getByRole('heading', { name: /Transactions 2/ })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Open Sell DEMO' })).toHaveLength(2)
    expect(document.querySelectorAll('[data-search-match]')).toHaveLength(2)
    expect(screen.queryByRole('button', { name: 'Select' })).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()
    accountView.unmount()

    render(
      <MemoryRouter initialEntries={['/accounts/2/holdings/2']}>
        <Routes>
          <Route path="/accounts/:id/holdings/:assetId" element={<AccountActivityPage view="asset" />} />
        </Routes>
      </MemoryRouter>,
    )
    const assetSearch = await screen.findByRole('searchbox', { name: 'Search' })
    await screen.findAllByRole('button', { name: 'Open Sell DEMO' })
    fireEvent.change(assetSearch, { target: { value: 'award release' } })
    await waitFor(() => expect(document.querySelectorAll('[data-search-match]')).toHaveLength(2))
    expect(screen.getAllByRole('button', { name: 'Open Sell DEMO' })).toHaveLength(2)
    for (const sell of screen.getAllByRole('row').filter((row) => row.textContent?.includes('Sell DEMO'))) {
      expect(snippetsIn(sell)).toHaveLength(1)
      expect(snippetsIn(sell)[0]).toContain('award release')
    }
    expect(screen.queryByRole('button', { name: 'Select' })).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()
  })

  it('quotes only the leg the single-asset query returned, not its attached partner', async () => {
    const [security, cash] = sellPair(971, 'SECURITY ONLY award release')
    const rows = [security, { ...cash, description: 'CASH PARTNER award release' }]
    installApi(rows)
    const portfolio = {
      ...brokerage,
      positions: [{ asset_id: demo.id, symbol: 'DEMO', kind: 'equity' as const, quantity: '2', value: '200' }],
    }
    server.use(http.get(`${API}/accounts/2`, () => HttpResponse.json({ data: portfolio })))

    render(
      <MemoryRouter initialEntries={['/accounts/2/holdings/2']}>
        <Routes>
          <Route path="/accounts/:id/holdings/:assetId" element={<AccountActivityPage view="asset" />} />
        </Routes>
      </MemoryRouter>,
    )
    const search = await screen.findByRole('searchbox', { name: 'Search' })
    fireEvent.change(search, { target: { value: 'award release' } })
    await waitFor(() => expect(document.querySelectorAll('[data-search-match]')).toHaveLength(1))
    const sell = screen.getByRole('button', { name: 'Open Sell DEMO' }).closest<HTMLElement>('[role="row"]')!
    // The paired trade still shows both amounts, but only the returned leg
    // explains the hit.
    expect(snippetsIn(sell)).toEqual(['SECURITY ONLY award release'])
    expect(sell).toHaveTextContent('+$100.00')
    expect(sell).not.toHaveTextContent('CASH PARTNER award release')
  })

  it('shows the reason for a one-leg match without inventing the other side', async () => {
    const [security, cash] = sellPair(951, 'Sale of DEMO shares with only security keyword')
    const rows = [security, { ...cash, description: 'Cash posting without the term' }, flow(961, 'Ordinary groceries')]
    installApi(rows)
    useTransactionsStore.setState({ filter: { search: 'only security keyword' } })
    renderPage(<TransactionsPage />)

    const single = await screen.findByRole('button', { name: 'Open Sale of DEMO shares with only security keyword' })
    expect(screen.getAllByRole('row')).toHaveLength(2)
    expect(screen.getByText('1 transaction')).toBeInTheDocument()
    expect(within(single.closest<HTMLElement>('[role="row"]')!).getByText('DEMO out')).toBeInTheDocument()
    expect(snippetsIn(single.closest<HTMLElement>('[role="row"]')!)).toHaveLength(1)
    expect(snippetsIn(single.closest<HTMLElement>('[role="row"]')!)[0]).toContain('only security keyword')
    expect(screen.queryByRole('button', { name: 'Open Sell DEMO' })).toBeNull()
    expect(screen.queryByText('Cash posting without the term')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Select' })).toBeNull()
  })
})
