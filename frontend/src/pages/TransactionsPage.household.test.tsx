import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import type { AccountBalance } from '../types/dashboard'
import type { Transaction } from '../types/transaction'
import { server } from '../test/server'
import { renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import { TransactionsPage } from './TransactionsPage'

const API = '/api/v1'
const list = <T,>(data: T[]) => HttpResponse.json({ data, total: data.length })

const checking = { ...fx.accountBalances[0], account_id: 1, name: 'Checking', balance: '1000', complete: true, owner_user_id: 1, visibility: 'full_read' as const }
const familyCard = { ...fx.accountBalances[0], account_id: 2, name: 'Family Card', account_type: 'credit_card', balance: '-100', complete: true, owner_user_id: 2, visibility: 'full_read' as const }
const quietVault = { ...fx.accountBalances[0], account_id: 3, name: 'Quiet Vault', account_type: 'savings', balance: '500', complete: true, owner_user_id: 2, visibility: 'reports_only' as const }
const sharedCar = { ...fx.accountBalances[0], account_id: 4, name: 'Shared Car', account_type: 'fixed_asset', balance: '20000', complete: true, owner_user_id: 2, visibility: 'full_read' as const }
const familyBroker = { ...fx.accountBalances[0], account_id: 5, name: 'Family Broker', account_type: 'investment', balance: '1000', complete: true, owner_user_id: 2, visibility: 'full_read' as const }
const ownBroker = { ...fx.accountBalances[0], account_id: 6, name: 'Own Broker', account_type: 'investment', balance: '1000', complete: true, owner_user_id: 1, visibility: 'full_read' as const }
const security = { ...fx.assetUSD, id: 2, symbol: 'SIM', kind: 'equity', precision: 4 }

const fixedCategory = { ...fx.categoryGroceries, id: 90, name: 'Fixed assets', slug: 'fixed-assets', parent_id: null }
const categories = [fx.categoryGroceries, fixedCategory]

const ownRow = {
  ...fx.transaction1, id: 101, user_id: 1, account_id: 1, category_id: fx.categoryGroceries.id,
  description: 'OWN COFFEE', description_clean: 'Own Coffee', merchant_name: 'Own Coffee',
}
const familyRow = {
  ...fx.transaction1, id: 102, user_id: 2, account_id: 2, category_id: fx.categoryGroceries.id,
  description: 'FAMILY DINNER', description_clean: 'Family Dinner', merchant_name: 'Family Dinner',
}
const privateAssetRow = {
  ...fx.transaction1, id: 103, user_id: 2, account_id: 2, category_id: 90,
  description: 'PRIVATE BUILDER', description_clean: 'Private Builder', merchant_name: 'Private Builder',
}
const sharedAssetRow = {
  ...fx.transaction1, id: 104, user_id: 2, account_id: 2, category_id: 90,
  fixed_asset_account_id: 4,
  description: 'SHARED DEALER', description_clean: 'Shared Dealer', merchant_name: 'Shared Dealer',
}
const splitRow = {
  ...fx.transaction1, id: 105, user_id: 2, account_id: 2, category_id: 90,
  description: 'SPLIT BUILDER', description_clean: 'Split Builder', merchant_name: 'Split Builder',
  splits: [
    { id: 1, transaction_id: 105, category_id: 90, amount: '-50' },
    { id: 2, transaction_id: 105, category_id: 90, amount: '-50', fixed_asset_account_id: 4 },
  ],
}

let requests: URL[] = []
server.events.on('request:start', ({ request }) => {
  requests.push(new URL(request.url))
})
const transactionRequests = () => requests.filter((u) => u.pathname === `${API}/transactions`)
const sharedAccountRequests = () => requests.filter((u) => u.pathname === `${API}/dashboard/accounts` && u.searchParams.get('scope') === 'household')

function installHouseholdTransactionHandlers(options: {
  accounts?: AccountBalance[]
  rows?: Transaction[]
  reportsOnly?: number
  total?: number
} = {}) {
  const {
    accounts = [checking, familyCard, quietVault, sharedCar],
    rows = [ownRow, familyRow],
    reportsOnly = 1,
  } = options
  const total = options.total ?? rows.length
  server.use(
    http.get(`${API}/categories`, () => list(categories)),
    http.get(`${API}/assets`, () => list([fx.assetUSD, security])),
    http.get(`${API}/accounts`, () => list([fx.account1, { ...fx.account1, id: 9, name: 'Rainy Day' }])),
    http.get(`${API}/dashboard/accounts`, ({ request }) => {
      const scope = new URL(request.url).searchParams.get('scope')
      return list(scope === 'household' ? accounts : fx.accountBalances)
    }),
    http.get(`${API}/transactions/tags`, ({ request }) => {
      const scope = new URL(request.url).searchParams.get('scope')
      return list(scope === 'household' ? [{ name: 'trip', count: 1 }] : [{ name: 'vacation', count: 2 }])
    }),
    http.get(`${API}/transactions`, ({ request }) => {
      const url = new URL(request.url)
      if (url.searchParams.get('scope') === 'household') {
        return HttpResponse.json({ data: rows, total, limit: 50, offset: Number(url.searchParams.get('offset') ?? 0), reports_only_accounts: reportsOnly })
      }
      return list(fx.transactions)
    }),
  )
}

describe('TransactionsPage household view', () => {
  beforeEach(() => {
    resetStores()
    requests = []
    setHouseholdScope(10)
    installHouseholdTransactionHandlers()
  })

  it('merges both members’ rows with account and owner, shows the reports-only note, and hides personal-only buttons', async () => {
    renderPage(<TransactionsPage />, '/h/transactions')
    expect(screen.getByRole('group', { name: 'Book' })).toBeVisible()
    expect(await screen.findByText('Own Coffee')).toBeInTheDocument()
    expect(screen.getByText('Family Dinner')).toBeInTheDocument()
    expect(screen.getAllByText(/· You/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/· Household member/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Checking/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Family Card/).length).toBeGreaterThan(0)
    expect(screen.getByRole('status')).toHaveTextContent(/1 shared account.*not listed/i)

    expect(screen.queryByRole('button', { name: /Add transaction/i })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Import' })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Rules' })).toBeNull()
    expect(screen.queryByText(/Organize/)).toBeNull()
    expect(screen.queryByRole('button', { name: /New category/i })).toBeNull()
    expect(transactionRequests().some((u) => u.searchParams.get('scope') === 'household')).toBe(true)
    expect(transactionRequests().some((u) => !u.searchParams.has('scope'))).toBe(false)
  })

  it('offers only viewable accounts in the account filter', async () => {
    renderPage(<TransactionsPage />, '/h/transactions')
    await screen.findByText('Own Coffee')
    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    const dialog = screen.getByRole('dialog', { name: 'Filters' })
    const select = within(dialog).getByLabelText('Account') as HTMLSelectElement
    expect(Array.from(select.options).map((o) => o.textContent)).toEqual(['All', 'Checking', 'Family Card', 'Shared Car'])
    expect(Array.from(select.options).map((o) => o.textContent)).not.toContain('Quiet Vault')
    expect(Array.from(select.options).map((o) => o.textContent)).not.toContain('Rainy Day')
  })

  it('keeps family rows read-only and selectable only on the reader’s own rows', async () => {
    renderPage(<TransactionsPage />, '/h/transactions')
    await screen.findByText('Family Dinner')

    // Family row opens a view-only drawer.
    fireEvent.click(screen.getByRole('button', { name: 'Open FAMILY DINNER' }))
    const familyDrawer = screen.getByRole('dialog', { name: /Transaction FAMILY DINNER/ })
    expect(within(familyDrawer).getByText(/Read-only/)).toBeInTheDocument()
    expect(within(familyDrawer).queryByRole('button', { name: /Edit details/ })).toBeNull()
    expect(within(familyDrawer).queryByRole('button', { name: /Delete/ })).toBeNull()
    expect(within(familyDrawer).queryByRole('button', { name: /Category for/ })).toBeNull()
    fireEvent.click(within(familyDrawer).getByRole('button', { name: /Close/ }))

    // Own row keeps the editor.
    fireEvent.click(screen.getByRole('button', { name: 'Open OWN COFFEE' }))
    const ownDrawer = screen.getByRole('dialog', { name: /Transaction OWN COFFEE/ })
    expect(within(ownDrawer).getByRole('button', { name: /Edit details for OWN COFFEE/ })).toBeInTheDocument()
    expect(within(ownDrawer).getByRole('button', { name: /Delete OWN COFFEE/ })).toBeInTheDocument()
    expect(within(ownDrawer).queryByText(/Create rule/)).toBeNull()
    fireEvent.click(within(ownDrawer).getByRole('button', { name: /Close/ }))

    // Bulk select only offers the reader's own rows and select-all picks only them.
    fireEvent.click(screen.getByRole('button', { name: 'Select' }))
    expect(screen.queryByLabelText('Select FAMILY DINNER')).toBeNull()
    expect(screen.getByLabelText('Select OWN COFFEE')).toBeInTheDocument()
    fireEvent.click(screen.getByLabelText('Select all 1 selectable transactions on this page'))
    expect(screen.getByLabelText('Select OWN COFFEE')).toBeChecked()
  })

  it('shows Not added here for an unlisted fixed asset and the name for a shared one, without leaking the private name', async () => {
    installHouseholdTransactionHandlers({ rows: [privateAssetRow, sharedAssetRow, splitRow], reportsOnly: 0 })
    renderPage(<TransactionsPage />, '/h/transactions')
    await screen.findByText('Private Builder')
    expect(screen.queryByText('SECRET Jet')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Open PRIVATE BUILDER' }))
    let drawer = screen.getByRole('dialog', { name: /Transaction PRIVATE BUILDER/ })
    expect(within(drawer).getByText('Not added here')).toBeInTheDocument()
    fireEvent.click(within(drawer).getByRole('button', { name: /Close/ }))

    fireEvent.click(screen.getByRole('button', { name: 'Open SHARED DEALER' }))
    drawer = screen.getByRole('dialog', { name: /Transaction SHARED DEALER/ })
    expect(within(drawer).getByText('Shared Car')).toBeInTheDocument()
    expect(within(drawer).queryByText('Not added here')).toBeNull()
    fireEvent.click(within(drawer).getByRole('button', { name: /Close/ }))

    fireEvent.click(screen.getByRole('button', { name: 'Open SPLIT BUILDER' }))
    drawer = screen.getByRole('dialog', { name: /Transaction SPLIT BUILDER/ })
    expect(within(drawer).getByText('Fixed asset: Not added here')).toBeInTheDocument()
    expect(within(drawer).getByText('Fixed asset: Shared Car')).toBeInTheDocument()
  })

  it('shows household cash amounts with their cents and keeps edit details free of cost for cash rows', async () => {
    const cashOut = { ...ownRow, id: 111, description: 'CASH OUT', description_clean: 'Cash Out', merchant_name: 'Cash Out', asset_id: fx.assetUSD.id, amount: '-45.00' }
    const cashIn = { ...ownRow, id: 112, description: 'CASH IN', description_clean: 'Cash In', merchant_name: 'Cash In', asset_id: fx.assetUSD.id, amount: '12.50' }
    installHouseholdTransactionHandlers({ rows: [cashOut, cashIn], reportsOnly: 0 })
    renderPage(<TransactionsPage />, '/h/transactions')
    const out = (await screen.findByText('Cash Out')).closest('[role="row"]') as HTMLElement
    expect(out).toHaveTextContent('−$45.00')
    const income = screen.getByText('Cash In').closest('[role="row"]') as HTMLElement
    expect(income).toHaveTextContent('$12.50')

    fireEvent.click(screen.getByRole('button', { name: 'Open CASH OUT' }))
    let drawer = screen.getByRole('dialog', { name: /Transaction CASH OUT/ })
    expect(drawer).toHaveTextContent('−$45.00')
    fireEvent.click(within(drawer).getByRole('button', { name: /Edit details for CASH OUT/ }))
    expect(screen.queryByLabelText('Total cost')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    fireEvent.click(within(drawer).getByRole('button', { name: /Close/ }))

    fireEvent.click(screen.getByRole('button', { name: 'Open CASH IN' }))
    drawer = screen.getByRole('dialog', { name: /Transaction CASH IN/ })
    expect(drawer).toHaveTextContent('$12.50')
    fireEvent.click(within(drawer).getByRole('button', { name: /Edit details for CASH IN/ }))
    expect(screen.queryByLabelText('Total cost')).toBeNull()
  })

  it('tells trade legs apart by the account’s cash asset, like the personal view', async () => {
    const leg = (id: number, accountID: number, assetID: number, amount: string, pairID: number, userID: number): Transaction => ({
      ...fx.transaction1, id, user_id: userID, account_id: accountID, asset_id: assetID, kind: 'trade_leg',
      category_id: null, amount, description: `LEG ${id}`, description_clean: null, merchant_name: null,
      transfer_pair_id: pairID,
    })
    const rows = [
      leg(201, familyBroker.account_id, security.id, '0.125', 202, 2),
      leg(202, familyBroker.account_id, fx.assetUSD.id, '-25.00', 201, 2),
      leg(203, ownBroker.account_id, security.id, '-0.5', 204, 1),
      leg(204, ownBroker.account_id, fx.assetUSD.id, '100.00', 203, 1),
    ]
    installHouseholdTransactionHandlers({ accounts: [checking, familyCard, quietVault, sharedCar, familyBroker, ownBroker], rows, reportsOnly: 0 })
    renderPage(<TransactionsPage />, '/h/transactions')

    const buy = await screen.findByRole('row', { name: /Buy SIM/ })
    expect(buy).toHaveTextContent('+0.125 SIM')
    expect(buy).toHaveTextContent('−$25.00')
    const sell = screen.getByRole('row', { name: /Sell SIM/ })
    expect(sell).toHaveTextContent('−0.5 SIM')
    expect(sell).toHaveTextContent('+$100.00')

    // A family member's trade leads nowhere in the reader's personal book.
    fireEvent.click(within(buy).getByRole('button', { name: /^Open/ }))
    let drawer = screen.getByRole('dialog', { name: 'Buy SIM' })
    let sides = within(screen.getByRole('list', { name: 'Trade legs' })).getAllByRole('listitem').map((item) => item.textContent)
    expect(sides).toEqual([
      expect.stringMatching(/SIM in.*\+0\.125 SIM/),
      expect.stringMatching(/USD out.*−\$25\.00/),
    ])
    expect(within(drawer).queryByRole('link', { name: /in Investments/ })).toBeNull()
    fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))

    // The reader's own shared trade keeps its link to personal Investments.
    fireEvent.click(within(sell).getByRole('button', { name: /^Open/ }))
    drawer = screen.getByRole('dialog', { name: 'Sell SIM' })
    sides = within(screen.getByRole('list', { name: 'Trade legs' })).getAllByRole('listitem').map((item) => item.textContent)
    expect(sides).toEqual([
      expect.stringMatching(/SIM out.*−0\.5 SIM/),
      expect.stringMatching(/USD in.*\+\$100\.00/),
    ])
    expect(within(drawer).getByRole('link', { name: 'View SIM in Investments' })).toBeInTheDocument()
  })

  it('keeps the reports-only count independent of search and drops stale rows when sharing changes', async () => {
    let changed = false
    server.use(
      http.get(`${API}/dashboard/accounts`, ({ request }) => {
        const scope = new URL(request.url).searchParams.get('scope')
        const accounts = changed
          ? [checking, { ...familyCard, visibility: 'reports_only' }, quietVault, sharedCar]
          : [checking, familyCard, quietVault, sharedCar]
        return list(scope === 'household' ? accounts : fx.accountBalances)
      }),
      http.get(`${API}/transactions`, ({ request }) => {
        const url = new URL(request.url)
        if (url.searchParams.get('scope') !== 'household') return list(fx.transactions)
        if (changed) {
          return HttpResponse.json({ data: [ownRow], total: 1, limit: 50, offset: 0, reports_only_accounts: 2 })
        }
        const search = url.searchParams.get('search')
        const rows = search ? rowsMatching(search) : [ownRow, familyRow]
        return HttpResponse.json({ data: rows, total: rows.length, limit: 50, offset: 0, reports_only_accounts: 1 })
      }),
    )
    function rowsMatching(search: string) {
      return [ownRow, familyRow].filter((row) => row.merchant_name.toLowerCase().includes(search.toLowerCase()))
    }
    renderPage(<TransactionsPage />, '/h/transactions')
    await screen.findByText('Family Dinner')
    expect(screen.getByRole('status')).toHaveTextContent(/1 shared account/)

    // Search keeps the same count even when nothing matches.
    fireEvent.change(screen.getByLabelText('Search'), { target: { value: 'zzz' } })
    await waitFor(() => expect(screen.getByText('No transactions match these filters.')).toBeInTheDocument())
    expect(screen.getByRole('status')).toHaveTextContent(/1 shared account/)

    // The family lowers the share; the next filter read drops the family row
    // and updates the count, and old cached answers do not come back.
    changed = true
    fireEvent.change(screen.getByLabelText('Search'), { target: { value: '' } })
    await waitFor(() => expect(screen.getByText('Own Coffee')).toBeInTheDocument())
    expect(screen.queryByText('Family Dinner')).toBeNull()
    expect(screen.getByRole('status')).toHaveTextContent(/2 shared accounts/)
    expect(sharedAccountRequests().length).toBeGreaterThan(1)
  })
})
