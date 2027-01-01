import { expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { renderPage } from '../../test/testUtils'
import { AccountFormModal } from './AccountFormModal'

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
  await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({ unsecured: true })))
})
