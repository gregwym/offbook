import { fireEvent, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { renderPage, resetStores, setHouseholdScope, signInAs } from '../test/testUtils'
import { AccountsPage } from './AccountsPage'

const API = '/api/v1'
const list = <T,>(data: T[]) => HttpResponse.json({ data, total: data.length })

const checking = { ...fx.accountBalances[0], account_id: 1, name: 'Checking', balance: '1000', complete: true, owner_user_id: 1, visibility: 'full_read' as const }
const familySavings = { ...fx.accountBalances[0], account_id: 21, name: 'Family Savings', account_type: 'savings', balance: '500', complete: true, owner_user_id: 2, visibility: 'full_read' as const }
const quietVault = { ...fx.accountBalances[0], account_id: 22, name: 'Quiet Vault', account_type: 'savings', balance: '300', complete: true, owner_user_id: 2, visibility: 'reports_only' as const }
const rainyDay = { ...fx.account1, id: 3, name: 'Rainy Day', balance: '5000', balance_complete: true }

const sharedBalances = [checking, familySavings, quietVault]
const sharedChanges = [
  { account_id: 1, change: '10' },
  { account_id: 21, change: '20' },
  { account_id: 22, change: '30' },
]
const ownAccounts = [{ ...fx.account1, balance: '1000' }, rainyDay]
const ownChanges = [{ account_id: 1, change: '10' }, { account_id: 3, change: '40' }]

function installHouseholdHandlers(shared = sharedBalances) {
  server.use(
    http.get(`${API}/accounts`, () => list(ownAccounts)),
    http.get(`${API}/dashboard/accounts`, ({ request }) => {
      const scope = new URL(request.url).searchParams.get('scope')
      return list(scope === 'household' ? shared : fx.accountBalances)
    }),
    http.get(`${API}/dashboard/account-changes`, ({ request }) => {
      const scope = new URL(request.url).searchParams.get('scope')
      return list(scope === 'household' ? sharedChanges : ownChanges)
    }),
    http.get(`${API}/household/accounts/:id/transactions`, ({ params }) => HttpResponse.json({
      data: [{ ...fx.transaction1, id: 501, account_id: Number(params.id), user_id: 2, description: 'Car Service', merchant_name: 'Car Service' }],
      total: 1, limit: 50, offset: 0,
    })),
  )
}

describe('AccountsPage household view', () => {
  beforeEach(() => {
    resetStores()
    setHouseholdScope(10)
    installHouseholdHandlers()
  })

  it('lists shared accounts with owners, totals only shared accounts, and puts own unshared accounts under Not shared', async () => {
    renderPage(<AccountsPage />, '/h/accounts')
    expect(screen.getByRole('group', { name: 'Book' })).toBeVisible()
    expect(screen.getByRole('link', { name: 'Sharing settings' })).toHaveAttribute('href', '/settings/household')
    expect(screen.queryByRole('link', { name: /Add account/i })).toBeNull()

    expect(await screen.findByText('Family Savings')).toBeInTheDocument()
    expect(screen.getByText('Quiet Vault')).toBeInTheDocument()
    expect(screen.getAllByText('You').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Household member').length).toBeGreaterThan(0)
    // 1000 + 500 + 300; Rainy Day's 5000 is not in household figures.
    expect(screen.getByLabelText('Accounts summary')).toHaveTextContent('Net worth$1,800.00')
    expect(screen.getByRole('heading', { name: '3 accounts' })).toBeInTheDocument()

    const notShared = screen.getByRole('region', { name: 'Not shared accounts' })
    expect(within(notShared).getByText('Rainy Day')).toBeInTheDocument()
    expect(within(notShared).queryByText('Checking')).toBeNull()
    expect(within(notShared).getByRole('link', { name: 'Rainy Day' })).toHaveAttribute('href', '/accounts/3')
  })

  it('opens a fully visible family account read-only, keeps a reports-only one closed, and hides owner actions', async () => {
    renderPage(<AccountsPage />, '/h/accounts')
    const familyName = await screen.findByRole('button', { name: 'Family Savings' })
    expect(screen.queryByRole('button', { name: 'Quiet Vault' })).toBeNull()
    expect(screen.queryByRole('button', { name: /^Manage / })).toBeNull()
    expect(screen.queryByText(/Connected|Reconnect|Edit account/i)).toBeNull()

    fireEvent.click(familyName)
    const dialog = await screen.findByRole('dialog', { name: 'Family Savings' })
    expect(await within(dialog).findByText('Car Service')).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /Edit details|Delete/i })).toBeNull()
    expect(within(dialog).getAllByText(/Read-only/).length).toBeGreaterThan(0)
  })

  it('both members see the same household totals', async () => {
    const first = renderPage(<AccountsPage />, '/h/accounts')
    expect(await screen.findByLabelText('Accounts summary')).toHaveTextContent('Net worth$1,800.00')
    first.unmount()

    // The partner's own unshared account list differs; shared rows are the same.
    signInAs(2)
    server.use(http.get(`${API}/accounts`, () => list([{ ...fx.account1, id: 9, name: 'Partner Private', balance: '9000' }])))
    renderPage(<AccountsPage />, '/h/accounts')
    expect(await screen.findByLabelText('Accounts summary')).toHaveTextContent('Net worth$1,800.00')
    expect(screen.getByRole('heading', { name: '3 accounts' })).toBeInTheDocument()
    expect(within(screen.getByRole('region', { name: 'Not shared accounts' })).getByText('Partner Private')).toBeInTheDocument()
  })

  it('the personal /accounts link still lists only the user’s own accounts and the Add account button', async () => {
    renderPage(<AccountsPage />, '/accounts')
    expect(await screen.findByText('Rainy Day')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Add account/i })).toHaveAttribute('href', '/accounts/add')
    expect(screen.queryByText('Family Savings')).toBeNull()
    expect(screen.queryByText('Quiet Vault')).toBeNull()
    expect(screen.getByRole('group', { name: 'Book' })).toBeVisible()
  })
})
