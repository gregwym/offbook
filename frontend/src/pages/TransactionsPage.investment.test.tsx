import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { useAssetsStore } from '../store/assetsStore'
import { useTransactionsStore } from '../store/transactionsStore'
import type { Account } from '../types/account'
import type { Asset } from '../types/asset'
import type { Transaction } from '../types/transaction'
import { AccountActivityPage } from './AccountActivityPage'
import { TransactionsPage } from './TransactionsPage'

beforeEach(resetStores)

// legsOf opens a trade's drawer and reads its two sides.
function legsOf(row: HTMLElement) {
  fireEvent.click(within(row).getByRole('button', { name: /^Open/ }))
  return within(screen.getByRole('list', { name: 'Trade legs' })).getAllByRole('listitem').map((leg) => leg.textContent)
}

it('shows a brokerage purchase and sale as activities with inspectable ledger legs', async () => {
  const portfolio: Account = {
    ...fx.account1, id: 2, name: 'Fixture portfolio', account_type: 'investment',
    positions: [{ asset_id: 2, symbol: 'SIM', kind: 'equity', quantity: '0.1255', value: '12.55' }],
  }
  const security: Asset = { ...fx.assetUSD, id: 2, kind: 'equity', symbol: 'SIM', precision: 4 }
  const imported: Transaction = {
    ...fx.transaction1,
    account_id: portfolio.id,
    source: 'plaid',
    category_id: null,
    description: 'DEBIT',
    description_clean: null,
    merchant_name: null,
    kind: 'trade_leg',
  }
  const rows: Transaction[] = [
    { ...imported, description: 'CREDIT', id: 14, transfer_pair_id: 13, amount: '12.50' },
    { ...imported, description: 'CREDIT', id: 13, transfer_pair_id: 14, asset_id: security.id, amount: '-0.125' },
    { ...imported, id: 12, transfer_pair_id: 11, amount: '-25.00' },
    { ...imported, id: 11, transfer_pair_id: 12, asset_id: security.id, amount: '0.000125500000', notes: 'Keep this note' },
    { ...imported, id: 15, kind: 'flow', amount: '-45', description: 'Cash withdrawal' },
    { ...imported, id: 16, kind: 'flow', amount: '-2', description: 'Brokerage fee' },
    { ...imported, id: 17, kind: 'adjustment', amount: '4', description: 'Reconciliation adjustment' },
  ]
  const accountQueries: URLSearchParams[] = []
  server.use(
    http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })),
    http.get('/api/v1/assets', () => HttpResponse.json({ data: [fx.assetUSD, security], total: 2 })),
    http.get('/api/v1/transactions', ({ request }) => {
      const params = new URL(request.url).searchParams
      if (params.has('unsettled') || params.get('account_id') !== String(portfolio.id)) {
        return HttpResponse.json({ data: [], total: 0 })
      }
      accountQueries.push(params)
      if (params.has('asset_id')) {
        const trade = { ...rows[3], trade_partner: rows[2] }
        if (params.get('offset') === '50') {
          return HttpResponse.json({ data: [{ ...rows[1], trade_partner: rows[0] }], total: 51 })
        }
        return HttpResponse.json({ data: [trade], total: 51 })
      }
      return HttpResponse.json({ data: rows, total: params.has('group_trades') ? 5 : rows.length })
    }),
  )

  render(
    <MemoryRouter initialEntries={[`/accounts/${portfolio.id}`]}>
      <Routes>
        <Route path="/accounts/:id" element={<AccountActivityPage view="transactions" />} />
        <Route path="/accounts/:id/holdings" element={<AccountActivityPage view="holdings" />} />
        <Route path="/accounts/:id/holdings/:assetId" element={<AccountActivityPage view="asset" />} />
      </Routes>
    </MemoryRouter>,
  )
  const buy = await screen.findByRole('row', { name: /Buy SIM/ })
  const sell = screen.getByRole('row', { name: /Sell SIM/ })
  expect(buy).toHaveTextContent('+0.0001255 SIM')
  expect(buy).toHaveTextContent('−$25.00')
  expect(sell).toHaveTextContent('−0.125 SIM')
  expect(sell).toHaveTextContent('+$12.50')
  expect(screen.getByText('Cash withdrawal')).toBeVisible()
  expect(screen.getByText('Brokerage fee')).toBeVisible()
  expect(screen.getByRole('row', { name: /Reconciliation adjustment/ })).toHaveTextContent('Adjustment')
  await waitFor(() => expect(accountQueries.some((params) => params.get('group_trades') === 'true')).toBe(true))
  expect(screen.getByRole('heading', { name: 'Transactions 5' })).toBeVisible()

  // The trade's drawer has both sides, and each side opens on its own.
  expect(legsOf(buy)).toEqual([expect.stringMatching(/SIM in.*\+0\.0001255 SIM/), expect.stringMatching(/USD out.*−\$25\.00/)])
  fireEvent.click(screen.getByRole('button', { name: 'Open SIM in' }))
  const side = screen.getByRole('dialog', { name: 'Transaction DEBIT' })
  expect(side).toHaveTextContent('Bank descriptionDEBIT')
  expect(within(side).getByRole('button', { name: 'Category for DEBIT' })).toBeVisible()
  expect(within(side).getByText('Keep this note')).toBeVisible()
  fireEvent.click(within(side).getByRole('button', { name: 'Edit details for DEBIT' }))
  expect(screen.getByRole('textbox', { name: 'Notes' })).toHaveValue('Keep this note')
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  fireEvent.click(within(side).getByRole('button', { name: 'Close' }))
  expect(screen.getByRole('button', { name: 'Open USD out' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))

  expect(legsOf(sell)).toEqual([expect.stringMatching(/SIM out.*−0\.125 SIM/), expect.stringMatching(/USD in.*\+\$12\.50/)])
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))

  fireEvent.click(screen.getByRole('link', { name: 'Holdings' }))
  fireEvent.click(await screen.findByRole('link', { name: /SIM.*Stocks.*transactions/ }))
  const assetBuy = await screen.findByRole('row', { name: /Buy SIM/ })
  expect(assetBuy).toHaveTextContent('−$25.00')
  expect(legsOf(assetBuy)).toEqual([expect.stringContaining('+0.0001255 SIM'), expect.stringContaining('−$25.00')])
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  expect(screen.queryByRole('row', { name: /Sell SIM/ })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Last page' }))
  expect(await screen.findByRole('row', { name: /Sell SIM/ })).toHaveTextContent('+$12.50')
  const holdingQueries = accountQueries.filter((params) => params.has('asset_id'))
  expect(holdingQueries.length).toBeGreaterThan(0)
  expect(holdingQueries.every((params) => params.get('asset_id') === '2' && !params.has('group_trades'))).toBe(true)
})


const portfolio: Account = {
  ...fx.account1,
  id: 2,
  name: 'Fixture portfolio',
  account_type: 'investment',
  positions: [],
}

const demo: Asset = { ...fx.assetUSD, id: 2, kind: 'equity', symbol: 'DEMO', precision: 3 }
const sim: Asset = { ...fx.assetUSD, id: 3, kind: 'equity', symbol: 'SIM', precision: 4 }

function ledgerRow(overrides: Partial<Transaction>): Transaction {
  return {
    ...fx.transaction1,
    account_id: 1,
    asset_id: 1,
    description: 'Grocery run',
    description_clean: null,
    merchant_name: null,
    ...overrides,
  }
}

function serving(getAssets: () => Asset[], getRows: () => Transaction[], onAssetRequest?: () => Response | Promise<Response> | null) {
  const counts = { assets: 0, transactions: 0 }
  server.use(
    http.get('/api/v1/accounts', () => HttpResponse.json({ data: [fx.account1, portfolio], total: 2 })),
    http.get('/api/v1/assets', async () => {
      counts.assets += 1
      const response = onAssetRequest?.()
      if (response) return response
      const catalog = getAssets()
      return HttpResponse.json({ data: catalog, total: catalog.length })
    }),
    http.get('/api/v1/transactions', ({ request }) => {
      counts.transactions += 1
      const params = new URL(request.url).searchParams
      let rows = getRows()
      const accountID = params.get('account_id')
      if (accountID) rows = rows.filter((t) => String(t.account_id) === accountID)
      const assetID = params.get('asset_id')
      if (assetID) rows = rows.filter((t) => String(t.asset_id) === assetID)
      return HttpResponse.json({ data: rows, total: rows.length })
    }),
  )
  return counts
}

const demoOpening = ledgerRow({
  id: 10, account_id: portfolio.id, asset_id: demo.id, kind: 'opening_balance',
  amount: '12.349000000000000000', description: 'Opening DEMO',
})
const demoTradeLeg = ledgerRow({
  id: 20, account_id: portfolio.id, asset_id: demo.id, kind: 'trade_leg',
  amount: '12.349000000000000000', transfer_pair_id: 21, description: 'Buy DEMO shares',
})
const tradeCashLeg = ledgerRow({
  id: 21, account_id: portfolio.id, asset_id: fx.assetUSD.id, kind: 'trade_leg',
  amount: '-123.490000000000000000', transfer_pair_id: 20, description: 'Pay for DEMO',
})

it('refreshes new securities in a warm session so an opening and its trade leg keep the code and units', async () => {
  let catalog = [fx.assetUSD]
  let rows = [ledgerRow({ id: 1, description: 'Grocery run' })]
  const counts = serving(() => catalog, () => rows)
  server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })))

  renderPage(<TransactionsPage />, '/transactions')
  expect(await screen.findByRole('row', { name: /Grocery run/ })).toHaveTextContent('−$50.00')
  await waitFor(() => expect(useAssetsStore.getState().loaded).toBe(true))
  expect(counts.assets).toBe(1)

  catalog = [fx.assetUSD, demo]
  rows = [demoOpening, demoTradeLeg, tradeCashLeg]
  await act(async () => { await useTransactionsStore.getState().fetch() })

  const opening = await screen.findByRole('row', { name: /Opening DEMO/ })
  await waitFor(() => expect(within(opening).getAllByText('12.349 DEMO').length).toBeGreaterThan(0))
  expect(opening).not.toHaveTextContent('USD')
  const trade = await screen.findByRole('row', { name: /Buy DEMO/ })
  expect(within(trade).getAllByText('+12.349 DEMO').length).toBeGreaterThan(0)
  expect(within(trade).getAllByText('−$123.49').length).toBeGreaterThan(0)
  expect(counts.assets).toBe(2)
})

it('keeps fractional quantities out of the account currency while the catalog refresh is pending or still missing them', async () => {
  let resolveCatalog: (() => void) | null = null
  const catalog = [fx.assetUSD]
  let rows = [ledgerRow({ id: 1, description: 'Grocery run' })]
  const counts = serving(() => catalog, () => rows, () => {
    if (counts.assets === 1) return null
    return new Promise<Response>((resolve) => {
      resolveCatalog = () => resolve(HttpResponse.json({ data: catalog, total: catalog.length }))
    })
  })
  server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })))

  renderPage(<TransactionsPage />, '/transactions')
  expect(await screen.findByRole('row', { name: /Grocery run/ })).toHaveTextContent('−$50.00')
  await waitFor(() => expect(useAssetsStore.getState().loaded).toBe(true))

  rows = [demoOpening, demoTradeLeg, tradeCashLeg]
  await act(async () => { await useTransactionsStore.getState().fetch() })
  const opening = await screen.findByRole('row', { name: /Opening DEMO/ })
  expect(counts.assets).toBe(2)
  await waitFor(() => expect(resolveCatalog).not.toBeNull())
  expect(within(opening).getAllByText('12.349 —').length).toBeGreaterThan(0)
  expect(opening).not.toHaveTextContent('USD')
  expect(screen.getAllByText('+12.349 —').length).toBeGreaterThan(0)
  expect(screen.queryByText('+$12.349')).not.toBeInTheDocument()

  await act(async () => { resolveCatalog?.(); await new Promise((resolve) => setTimeout(resolve, 30)) })
  expect(await screen.findByRole('row', { name: /Trade/ })).toBeVisible()
  expect(within(opening).getAllByText('12.349 —').length).toBeGreaterThan(0)
  expect(opening).not.toHaveTextContent('USD')
  expect(screen.queryByText('+$12.349')).not.toBeInTheDocument()
  expect(counts.assets).toBe(2)
})

it('stops refreshing when the catalog request fails and keeps noncash quantities unlabelled as USD', async () => {
  const catalog = [fx.assetUSD]
  let rows = [ledgerRow({ id: 1, description: 'Grocery run' })]
  const counts = serving(() => catalog, () => rows, () => {
    if (counts.assets === 1) return null
    return HttpResponse.json({ error: 'catalog unavailable' }, { status: 500 })
  })
  server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })))

  renderPage(<TransactionsPage />, '/transactions')
  expect(await screen.findByRole('row', { name: /Grocery run/ })).toHaveTextContent('−$50.00')
  await waitFor(() => expect(useAssetsStore.getState().loaded).toBe(true))

  rows = [demoOpening, demoTradeLeg, tradeCashLeg]
  await act(async () => { await useTransactionsStore.getState().fetch() })
  const opening = await screen.findByRole('row', { name: /Opening DEMO/ })
  await waitFor(() => expect(useAssetsStore.getState().loading).toBe(false))
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 30)) })
  expect(within(opening).getAllByText('12.349 —').length).toBeGreaterThan(0)
  expect(opening).not.toHaveTextContent('USD')
  expect(screen.queryByText('+$12.349')).not.toBeInTheDocument()
  expect(counts.assets).toBe(2)
})

it('shows two securities with their own effective precision, keeps cash and paired trades unchanged, and follows the account filter', async () => {
  const catalog = [fx.assetUSD, demo, sim]
  const rows = [
    ledgerRow({ id: 101, account_id: fx.account1.id, asset_id: fx.assetUSD.id, amount: '-12.500000000000000000', description: 'Coffee cash' }),
    ledgerRow({ id: 102, account_id: fx.account1.id, asset_id: fx.assetUSD.id, kind: 'opening_balance', amount: '25.500000000000000000', description: 'Cash opening' }),
    ledgerRow({ id: 103, account_id: portfolio.id, asset_id: demo.id, kind: 'opening_balance', amount: '12.349000000000000000', description: 'Opening DEMO' }),
    ledgerRow({ id: 104, account_id: portfolio.id, asset_id: sim.id, kind: 'opening_balance', amount: '0.000125500000', description: 'Opening SIM' }),
    ledgerRow({ id: 105, account_id: portfolio.id, asset_id: sim.id, kind: 'trade_leg', amount: '0.000125500000', transfer_pair_id: 106, description: 'Buy shares' }),
    ledgerRow({ id: 106, account_id: portfolio.id, asset_id: fx.assetUSD.id, kind: 'trade_leg', amount: '-25.000000000000000000', transfer_pair_id: 105, description: 'Pay cash' }),
  ]
  const counts = serving(() => catalog, () => rows)
  server.use(http.get('/api/v1/accounts', () => HttpResponse.json({ data: [fx.account1, portfolio], total: 2 })))
  server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })))

  renderPage(<TransactionsPage />, '/transactions')
  expect(await screen.findByRole('row', { name: /Coffee cash/ })).toHaveTextContent('−$12.50')
  expect(screen.getByRole('row', { name: /Cash opening/ })).toHaveTextContent('$25.50')
  const demoRow = screen.getByRole('row', { name: /Opening DEMO/ })
  const simRow = screen.getByRole('row', { name: /Opening SIM/ })
  expect(within(demoRow).getAllByText('12.349 DEMO').length).toBeGreaterThan(0)
  expect(demoRow).not.toHaveTextContent('SIM')
  expect(within(simRow).getAllByText('0.0001255 SIM').length).toBeGreaterThan(0)
  expect(simRow).not.toHaveTextContent('DEMO')
  const buy = screen.getByRole('row', { name: /Buy SIM/ })
  expect(buy).toHaveTextContent('+0.0001255 SIM')
  expect(buy).toHaveTextContent('−$25.00')
  expect(legsOf(buy)).toEqual([expect.stringContaining('+0.0001255 SIM'), expect.stringContaining('−$25.00')])
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  expect(counts.assets).toBe(1)

  fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
  fireEvent.change(screen.getByLabelText('Account'), { target: { value: String(fx.account1.id) } })
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('row', { name: /Opening DEMO/ })).not.toBeInTheDocument())
  expect(screen.getByRole('row', { name: /Coffee cash/ })).toHaveTextContent('−$12.50')
  expect(screen.getByRole('row', { name: /Cash opening/ })).toHaveTextContent('$25.50')
  expect(screen.queryByRole('row', { name: /Opening SIM/ })).not.toBeInTheDocument()

  fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
  fireEvent.change(screen.getByLabelText('Account'), { target: { value: String(portfolio.id) } })
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('row', { name: /Coffee cash/ })).not.toBeInTheDocument())
  const scopedDemo = screen.getByRole('row', { name: /Opening DEMO/ })
  expect(within(scopedDemo).getAllByText('12.349 DEMO').length).toBeGreaterThan(0)
  const scopedSim = screen.getByRole('row', { name: /Opening SIM/ })
  expect(within(scopedSim).getAllByText('0.0001255 SIM').length).toBeGreaterThan(0)
  expect(screen.getByRole('row', { name: /Buy SIM/ })).toHaveTextContent('+0.0001255 SIM')
  expect(counts.assets).toBe(1)
})

it('refreshes a security that first appears only inside a trade_partner', async () => {
  let catalog = [fx.assetUSD]
  let rows = [ledgerRow({ id: 1, description: 'Grocery run' })]
  const counts = serving(() => catalog, () => rows)
  server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })))

  renderPage(<TransactionsPage />, '/transactions')
  expect(await screen.findByRole('row', { name: /Grocery run/ })).toHaveTextContent('−$50.00')
  await waitFor(() => expect(useAssetsStore.getState().loaded).toBe(true))

  const partner = { ...demoTradeLeg, id: 20, transfer_pair_id: 21 }
  rows = [{ ...tradeCashLeg, id: 21, transfer_pair_id: 20, trade_partner: partner }]
  catalog = [fx.assetUSD, demo]
  await act(async () => { await useTransactionsStore.getState().fetch() })

  const trade = await screen.findByRole('row', { name: /Buy DEMO/ })
  expect(within(trade).getAllByText('+12.349 DEMO').length).toBeGreaterThan(0)
  expect(within(trade).getAllByText('−$123.49').length).toBeGreaterThan(0)
  expect(counts.assets).toBe(2)
})

it('coalesces simultaneous catalog refreshes into one request', async () => {
  let requests = 0
  let release: (() => void) | null = null
  server.use(http.get('/api/v1/assets', () => {
    requests += 1
    return new Promise<Response>((resolve) => {
      release = () => resolve(HttpResponse.json({ data: [fx.assetUSD, demo], total: 2 }))
    })
  }))
  const first = useAssetsStore.getState().refresh()
  const second = useAssetsStore.getState().refresh()
  await waitFor(() => expect(requests).toBe(1))
  await act(async () => {
    release?.()
    await Promise.all([first, second])
  })
  expect(requests).toBe(1)
  expect(useAssetsStore.getState().loading).toBe(false)
  expect(useAssetsStore.getState().assets.map((asset) => asset.symbol)).toEqual(['USD', 'DEMO'])
})
