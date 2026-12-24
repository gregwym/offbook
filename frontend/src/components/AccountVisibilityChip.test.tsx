import { expect, it } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import { AccountVisibilityChip } from './AccountVisibilityChip'

const url = '*/api/v1/accounts/1/shares'
const offline = () => HttpResponse.json({ error: 'offline' }, { status: 502 })
const shared = () => HttpResponse.json({ data: [{ account_id: 1, household_id: 10, visibility: 'balance_only' }], total: 1 })

it('never calls an account private when it could not check', async () => {
  let down = true
  server.use(http.get(url, () => down ? offline() : shared()))
  render(<AccountVisibilityChip accountID={1} householdID={10} />)
  const retry = await screen.findByRole('button', { name: 'Couldn’t check sharing' })
  expect(screen.queryByText('Private')).toBeNull()
  down = false
  fireEvent.click(retry)
  expect(await screen.findByRole('button', { name: 'Household visibility: Balance-only' })).toBeVisible()
})

it('says when a change was not saved', async () => {
  server.use(http.get(url, shared), http.put(url, offline))
  render(<AccountVisibilityChip accountID={1} householdID={10} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Household visibility: Balance-only' }))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Private' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Not saved. Try again.')
  expect(screen.getByRole('button', { name: 'Household visibility: Balance-only' })).toBeVisible()
})
