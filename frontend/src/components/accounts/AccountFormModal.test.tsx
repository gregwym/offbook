import { beforeEach, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { account1 } from '../../test/fixtures'
import { server } from '../../test/server'
import { renderPage, resetStores } from '../../test/testUtils'
import { todayISO } from '../../lib/today'
import type { Account } from '../../types/account'
import { AccountFormModal } from './AccountFormModal'

const home: Account = { ...account1, id: 8, name: 'Home', account_type: 'fixed_asset', balance: '500000.000000000000000000' }

function listAccounts(accounts: Account[], hidden: Account[] = []) {
  server.use(
    http.get('/api/v1/accounts', ({ request }) => {
      const inactive = new URL(request.url).searchParams.get('is_active') === 'false'
      return HttpResponse.json({ data: inactive ? hidden : accounts, total: inactive ? hidden.length : accounts.length })
    }),
  )
}

beforeEach(() => { resetStores() })

// #1243: whether an asset is behind a loan decides where its principal flows.
it('asks what a loan paid for and leaves it to the name until someone chooses', async () => {
  const onSubmit = vi.fn(() => Promise.resolve())
  renderPage(<AccountFormModal mode="create" onClose={() => {}} onSubmit={onSubmit} />, '/')
  expect(screen.queryByLabelText('What the loan paid for')).toBeNull()
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Tuition' } })
  fireEvent.change(screen.getByLabelText('Institution'), { target: { value: 'Example Lender' } })
  fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'loan' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
  expect(onSubmit).toHaveBeenLastCalledWith(expect.not.objectContaining({ unsecured: expect.anything() }))

  fireEvent.change(screen.getByLabelText('What the loan paid for'), { target: { value: 'true' } })
  await waitFor(() => expect(screen.getByRole('button', { name: 'Create' })).toBeEnabled())
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({ unsecured: true, fixed_asset_account_id: null })))
})

it('adds a fixed asset with an optional institution, value and date', async () => {
  const onSubmit = vi.fn(() => Promise.resolve())
  renderPage(<AccountFormModal mode="create" onClose={() => {}} onSubmit={onSubmit} />, '/')
  fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'fixed_asset' } })
  expect(screen.getByRole('option', { name: 'Fixed asset' })).toBeInTheDocument()
  expect(screen.getByLabelText('Institution (optional)')).toBeInTheDocument()
  expect(screen.getByLabelText('Current value (optional)')).toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Home' } })
  fireEvent.change(screen.getByLabelText('Current value (optional)'), { target: { value: '500,000' } })
  fireEvent.change(screen.getByLabelText('As of'), { target: { value: '2025-03-15' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
  expect(onSubmit).toHaveBeenLastCalledWith({
    name: 'Home',
    institution_slug: '',
    account_type: 'fixed_asset',
    currency: 'USD',
    last_four: null,
    balance: '500000',
    balance_as_of: '2025-03-15',
  })
})

it('rejects a fixed asset value that is not a number or a future date', async () => {
  const onSubmit = vi.fn(() => Promise.resolve())
  renderPage(<AccountFormModal mode="create" onClose={() => {}} onSubmit={onSubmit} />, '/')
  fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'fixed_asset' } })
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Home' } })
  fireEvent.change(screen.getByLabelText('Current value (optional)'), { target: { value: 'lots' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  expect(screen.getByRole('alert')).toHaveTextContent('Enter the value as a number')
  fireEvent.change(screen.getByLabelText('Current value (optional)'), { target: { value: '500000' } })
  fireEvent.change(screen.getByLabelText('As of'), { target: { value: '2999-01-01' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  expect(screen.getByRole('alert')).toHaveTextContent('The date can’t be in the future.')
  expect(onSubmit).not.toHaveBeenCalled()
})

it('offers only the two asset choices when no fixed asset exists', async () => {
  listAccounts([])
  const onSubmit = vi.fn(() => Promise.resolve())
  renderPage(<AccountFormModal mode="create" onClose={() => {}} onSubmit={onSubmit} />, '/')
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Car loan' } })
  fireEvent.change(screen.getByLabelText('Institution'), { target: { value: 'Example Lender' } })
  fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'loan' } })
  const select = screen.getByLabelText('What the loan paid for')
  await waitFor(() => expect(Array.from(select.querySelectorAll('option')).map((o) => o.textContent)).toEqual([
    'A home, car or other asset not added here',
    'No asset, such as a student loan',
  ]))
})

it('offers each added fixed asset and clears the link for No asset', async () => {
  listAccounts([home, { ...home, id: 9, name: 'Car', balance: '20000' }])
  const onSubmit = vi.fn(() => Promise.resolve())
  renderPage(<AccountFormModal mode="create" onClose={() => {}} onSubmit={onSubmit} />, '/')
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Mortgage' } })
  fireEvent.change(screen.getByLabelText('Institution'), { target: { value: 'Example Bank' } })
  fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'loan' } })
  const select = screen.getByLabelText('What the loan paid for')
  await waitFor(() => expect(Array.from(select.querySelectorAll('option')).map((o) => o.textContent)).toEqual([
    'Home', 'Car', 'A home, car or other asset not added here', 'No asset, such as a student loan',
  ]))
  fireEvent.change(select, { target: { value: '8' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({
    unsecured: false, fixed_asset_account_id: 8,
  })))
  fireEvent.change(select, { target: { value: 'true' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({
    unsecured: true, fixed_asset_account_id: null,
  })))
})

it('shows a hidden linked asset in the loan settings and keeps it chosen on save', async () => {
  const hiddenHome = { ...home, is_active: false }
  listAccounts([], [hiddenHome])
  const loan: Account = { ...account1, id: 3, name: 'Mortgage', account_type: 'loan', unsecured: false, fixed_asset_account_id: 8, balance: '-300000' }
  const onSubmit = vi.fn(() => Promise.resolve())
  renderPage(<AccountFormModal mode="edit" account={loan} onClose={() => {}} onSubmit={onSubmit} />, '/')
  const select = await screen.findByLabelText('What the loan paid for')
  await waitFor(() => expect(select).toHaveTextContent('Home (hidden)'))
  expect((select as HTMLSelectElement).value).toBe('8')
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({
    fixed_asset_account_id: 8, unsecured: false,
  })))
})

it('keeps an old page style save from choosing when the loan has no explicit choice', async () => {
  listAccounts([])
  const loan: Account = { ...account1, id: 3, name: 'Mortgage', account_type: 'loan', balance: '-300000' }
  const onSubmit = vi.fn(() => Promise.resolve())
  renderPage(<AccountFormModal mode="edit" account={loan} onClose={() => {}} onSubmit={onSubmit} />, '/')
  expect(screen.getByRole('option', { name: 'Go by the name' })).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
  expect(onSubmit).toHaveBeenLastCalledWith(expect.not.objectContaining({ fixed_asset_account_id: expect.anything() }))
  expect(onSubmit).toHaveBeenLastCalledWith(expect.not.objectContaining({ unsecured: expect.anything() }))
})

it('dates a new fixed asset today by default', () => {
  renderPage(<AccountFormModal mode="create" onClose={() => {}} onSubmit={vi.fn(() => Promise.resolve())} />, '/')
  fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'fixed_asset' } })
  expect(screen.getByLabelText('As of')).toHaveValue(todayISO())
})
