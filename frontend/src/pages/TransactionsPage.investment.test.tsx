import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import type { Account } from '../types/account'
import type { Asset } from '../types/asset'
import type { Transaction } from '../types/transaction'
import { AccountActivityPage } from './AccountActivityPage'

beforeEach(resetStores)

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
      if (params.get('reviewed') === 'false' || params.get('account_id') !== String(portfolio.id)) {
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
  expect(buy).toHaveTextContent('-25.00 USD')
  expect(sell).toHaveTextContent('-0.125 SIM')
  expect(sell).toHaveTextContent('+12.50 USD')
  expect(screen.getByText('Cash withdrawal')).toBeVisible()
  expect(screen.getByText('Brokerage fee')).toBeVisible()
  expect(screen.getByRole('link', { name: 'adjustment' })).toBeVisible()
  await waitFor(() => expect(accountQueries.some((params) => params.get('group_trades') === 'true')).toBe(true))
  expect(screen.getByText('5 total')).toBeVisible()

  fireEvent.click(within(buy).getByRole('button', { name: 'Expand trade' }))
  const executionRows = screen.getAllByRole('row', { name: /DEBIT/ })
  expect(executionRows).toHaveLength(2)
  const [securityRow, cashRow] = executionRows
  expect(within(securityRow).getByText('SIM in')).toBeVisible()
  expect(within(cashRow).getByText('USD out')).toBeVisible()
  expect(within(securityRow).getAllByText('+0.0001255 SIM')).toHaveLength(2)
  expect(within(cashRow).getAllByText('-25.00 USD')).toHaveLength(2)
  for (const row of executionRows) {
    expect(within(row).getAllByTitle('DEBIT')).toHaveLength(2)
    expect(within(row).getAllByRole('combobox', { name: 'Category for DEBIT' }).length).toBeGreaterThan(0)
  }
  fireEvent.click(screen.getByRole('button', { name: 'Note: Keep this note. Edit details for DEBIT' }))
  expect(screen.getByRole('textbox', { name: 'Notes' })).toHaveValue('Keep this note')
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

  fireEvent.click(within(sell).getByRole('button', { name: 'Expand trade' }))
  const sold = screen.getByRole('row', { name: /SIM out/ })
  const received = screen.getByRole('row', { name: /USD in/ })
  expect(within(sold).getAllByText('-0.125 SIM')).toHaveLength(2)
  expect(within(received).getAllByText('+12.50 USD')).toHaveLength(2)
  for (const row of [sold, received]) {
    expect(within(row).getAllByTitle('CREDIT')).toHaveLength(2)
  }

  fireEvent.click(screen.getByRole('link', { name: 'Holdings' }))
  fireEvent.click(await screen.findByRole('link', { name: /SIM.*Stocks.*transactions/ }))
  const assetBuy = await screen.findByRole('row', { name: /Buy SIM/ })
  expect(assetBuy).toHaveTextContent('-25.00 USD')
  fireEvent.click(within(assetBuy).getByRole('button', { name: 'Expand trade' }))
  expect(screen.getByRole('row', { name: /SIM in/ })).toHaveTextContent('+0.0001255 SIM')
  expect(screen.getByRole('row', { name: /USD out/ })).toHaveTextContent('-25.00 USD')
  expect(screen.queryByRole('row', { name: /Sell SIM/ })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Last page' }))
  expect(await screen.findByRole('row', { name: /Sell SIM/ })).toHaveTextContent('+12.50 USD')
  const holdingQueries = accountQueries.filter((params) => params.has('asset_id'))
  expect(holdingQueries.length).toBeGreaterThan(0)
  expect(holdingQueries.every((params) => params.get('asset_id') === '2' && !params.has('group_trades'))).toBe(true)
})
