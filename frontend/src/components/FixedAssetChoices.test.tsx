import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { resetStores } from '../test/testUtils'
import { useAccountsStore } from '../store/accountsStore'
import { SplitTransactionModal } from './SplitTransactionModal'
import { AddTransactionModal } from './transactions/AddTransactionModal'
import { TransactionDrawer } from './transactions/TransactionDrawer'
import type { Account } from '../types/account'
import type { Category } from '../types/category'
import type { Transaction } from '../types/transaction'

const fixedRoot: Category = { ...fx.categoryGroceries, id: 90, name: 'Fixed assets', slug: 'fixed-assets', parent_id: null, color: '#64748B' }
const fixedHomeCategory: Category = { ...fx.categoryGroceries, id: 91, name: 'Home improvements', slug: 'home-improvements', parent_id: 90 }
const categories = [fx.categoryGroceries, fixedRoot, fixedHomeCategory]
const homeAccount: Account = { ...fx.account1, id: 201, name: 'Home', account_type: 'fixed_asset' }
const carAccount: Account = { ...fx.account1, id: 202, name: 'Car', account_type: 'fixed_asset' }

function setupAccounts() {
  useAccountsStore.setState({ accounts: [fx.account1, homeAccount, carAccount], loaded: true, loading: false })
}

const pickCategory = (part: number, name: string) => {
  fireEvent.click(screen.getByRole('button', { name: `Category for part ${part}` }))
  fireEvent.click(within(screen.getByRole('listbox', { name: `Category for part ${part}` })).getByRole('option', { name }))
}

describe('Fixed asset choices on payments and splits (#1243)', () => {
  beforeEach(() => {
    resetStores()
    setupAccounts()
  })

  it('offers every added asset and Not added here on a Fixed assets payment, and hides the choice otherwise', () => {
    const onFixedAssetChange = vi.fn()
    const tx: Transaction = { ...fx.transaction1, category_id: 90, fixed_asset_account_id: null }
    const props = {
      tx, error: null, note: null, account: fx.account1, asset: fx.assetUSD, categories,
      category: fixedRoot, categoryByID: new Map(categories.map((c) => [c.id, c])),
      onCategoryChange: vi.fn(), onFixedAssetChange, onSplit: vi.fn(), onEdit: vi.fn(), onRecords: vi.fn(),
      onCreateRule: vi.fn(), onToggleHidden: vi.fn(), onTagClick: vi.fn(), onDelete: vi.fn(), onClose: vi.fn(),
    }
    const { rerender } = render(<MemoryRouter><TransactionDrawer {...props} /></MemoryRouter>)
    const select = screen.getByRole('combobox', { name: /^Fixed asset for/ })
    expect(within(select).getAllByRole('option').map((o) => o.textContent)).toEqual(['Not added here', 'Home', 'Car'])
    expect(select).toHaveValue('')
    fireEvent.change(select, { target: { value: '201' } })
    expect(onFixedAssetChange).toHaveBeenCalledWith(201)

    rerender(<MemoryRouter><TransactionDrawer {...props} tx={{ ...tx, fixed_asset_account_id: 201 }} /></MemoryRouter>)
    expect(screen.getByRole('combobox', { name: /^Fixed asset for/ })).toHaveValue('201')

    // A subcategory under Fixed assets also offers the asset choice.
    rerender(<MemoryRouter><TransactionDrawer {...props} tx={{ ...tx, category_id: 91 }} category={fixedHomeCategory} /></MemoryRouter>)
    expect(screen.getByRole('combobox', { name: /^Fixed asset for/ })).toBeVisible()

    rerender(<MemoryRouter><TransactionDrawer {...props} tx={{ ...tx, category_id: 1 }} category={fx.categoryGroceries} /></MemoryRouter>)
    expect(screen.queryByRole('combobox', { name: /^Fixed asset for/ })).toBeNull()
  })

  it('adds a new Fixed assets payment with the default Not added here, then with a picked asset', async () => {
    const bodies: Array<Record<string, unknown>> = []
    server.use(
      http.post('*/transactions', async ({ request }) => {
        bodies.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: fx.transaction1 }, { status: 201 })
      }),
    )
    const onSubmit = vi.fn(async () => undefined)
    const { unmount } = render(
      <AddTransactionModal accounts={[fx.account1, homeAccount, carAccount]} categories={categories} onClose={vi.fn()} onSubmit={onSubmit} />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Category' }))
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Category' })).getByRole('option', { name: 'Fixed assets' }))
    const select = screen.getByLabelText('Fixed asset') as HTMLSelectElement
    expect(Array.from(select.options).map((o) => o.textContent)).toEqual(['Not added here', 'Home', 'Car'])
    expect(select.value).toBe('')
    fireEvent.change(select, { target: { value: '201' } })
    fireEvent.change(screen.getByLabelText('Description'), { target: { value: 'Home deposit' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({
      category_id: 90, fixed_asset_account_id: 201, description: 'Home deposit',
    }))
    expect(bodies).toHaveLength(0)

    onSubmit.mockClear()
    unmount()
    render(
      <AddTransactionModal accounts={[fx.account1, homeAccount, carAccount]} categories={categories} onClose={vi.fn()} onSubmit={onSubmit} />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Category' }))
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Category' })).getByRole('option', { name: 'Fixed assets' }))
    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({
      category_id: 90, fixed_asset_account_id: null,
    }))
  })

  it('splits under Fixed assets with an asset per line, leaving a Fees line without one', async () => {
    let body: unknown
    server.use(
      http.put('/api/v1/transactions/:id/splits', async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ data: { ...fx.transaction1, splits: [] } })
      }),
    )
    const tx: Transaction = { ...fx.transaction1, amount: '-50000', category_id: 90 }
    render(
      <MemoryRouter>
        <SplitTransactionModal tx={tx} currency="USD" categories={categories} onClose={vi.fn()} onSaved={vi.fn()} />
      </MemoryRouter>,
    )
    const part1Asset = screen.getByRole('combobox', { name: 'Fixed asset for part 1' })
    expect(within(part1Asset).getAllByRole('option').map((o) => o.textContent)).toEqual(['Not added here', 'Home', 'Car'])
    expect(part1Asset).toHaveValue('')
    fireEvent.change(part1Asset, { target: { value: '201' } })
    fireEvent.change(screen.getByLabelText('Amount for part 1'), { target: { value: '30000' } })
    expect(screen.getByLabelText('Amount for part 2')).toHaveValue('20000.00')
    fireEvent.change(screen.getByLabelText('Amount for part 2'), { target: { value: '15000' } })
    pickCategory(2, 'Fixed assets')
    fireEvent.change(screen.getByRole('combobox', { name: 'Fixed asset for part 2' }), { target: { value: '202' } })
    fireEvent.click(screen.getByRole('button', { name: /Add part/ }))
    fireEvent.change(screen.getByLabelText('Amount for part 3'), { target: { value: '5000' } })
    pickCategory(3, 'Groceries')
    expect(screen.queryByRole('combobox', { name: 'Fixed asset for part 3' })).toBeNull()
    expect(screen.getByRole('status')).toHaveTextContent('Fully allocated.')
    fireEvent.click(screen.getByRole('button', { name: 'Save split' }))
    await waitFor(() => expect(body).toBeDefined())
    expect(body).toEqual({
      splits: [
        { category_id: 90, amount: '-30000', fixed_asset_account_id: 201 },
        { category_id: 90, amount: '-15000', fixed_asset_account_id: 202 },
        { category_id: 1, amount: '-5000' },
      ],
    })
  })

  it('keeps a saved split line asset when saving again and clears it when the line leaves Fixed assets', async () => {
    let body: unknown
    server.use(
      http.put('/api/v1/transactions/:id/splits', async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ data: { ...fx.transaction1, splits: [] } })
      }),
    )
    const tx: Transaction = {
      ...fx.transaction1, amount: '-50000', category_id: 90,
      splits: [
        { id: 1, transaction_id: 1, category_id: 90, amount: '-30000', fixed_asset_account_id: 201 },
        { id: 2, transaction_id: 1, category_id: 90, amount: '-20000', fixed_asset_account_id: null },
      ],
    }
    render(
      <MemoryRouter>
        <SplitTransactionModal tx={tx} currency="USD" categories={categories} onClose={vi.fn()} onSaved={vi.fn()} />
      </MemoryRouter>,
    )
    expect(screen.getByRole('combobox', { name: 'Fixed asset for part 1' })).toHaveValue('201')
    expect(screen.getByRole('combobox', { name: 'Fixed asset for part 2' })).toHaveValue('')
    pickCategory(2, 'Groceries')
    expect(screen.queryByRole('combobox', { name: 'Fixed asset for part 2' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Save split' }))
    await waitFor(() => expect(body).toBeDefined())
    expect(body).toEqual({
      splits: [
        { category_id: 90, amount: '-30000', fixed_asset_account_id: 201 },
        { category_id: 1, amount: '-20000' },
      ],
    })
  })
})
