import { expect, it } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import { AccountVisibilityChip } from './AccountVisibilityChip'

const url = '*/api/v1/accounts/1/shares'
const offline = () => HttpResponse.json({ error: 'offline' }, { status: 502 })
const shared = () => HttpResponse.json({ data: [{ account_id: 1, household_id: 10, visibility: 'reports_only' }], total: 1 })

it('never calls an account private when it could not check', async () => {
  let down = true
  server.use(http.get(url, () => down ? offline() : shared()))
  render(<AccountVisibilityChip accountID={1} householdID={10} />)
  const retry = await screen.findByRole('button', { name: 'Couldn’t check sharing' })
  expect(screen.queryByText('Not shared')).toBeNull()
  down = false
  fireEvent.click(retry)
  expect(await screen.findByRole('button', { name: 'Household visibility: In household reports' })).toBeVisible()
})

it('offers the two household levels and not shared with their explanations', async () => {
  server.use(http.get(url, shared))
  render(<AccountVisibilityChip accountID={1} householdID={10} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Household visibility: In household reports' }))
  expect(await screen.findByRole('menuitemradio', { name: 'Not shared' })).toHaveTextContent('Hidden from the household. New accounts start here.')
  expect(screen.getByRole('menuitemradio', { name: 'In household reports' })).toHaveTextContent('Balance and totals count in household reports. Transactions, merchants and holdings stay private.')
  expect(screen.getByRole('menuitemradio', { name: 'Fully visible' })).toHaveTextContent('household members can see this account’s transactions, merchants, recurring charges and holdings. Read-only.')
  expect(screen.queryByRole('menuitemradio', { name: /Balance/i })).toBeNull()
})

it('keeps the level and asks to refresh when the server refuses an old choice', async () => {
  server.use(http.get(url, shared), http.put(url, () => HttpResponse.json({
    error: 'invalid visibility; refresh the page and choose a sharing level again', code: 'INVALID_REQUEST',
  }, { status: 400 })))
  render(<AccountVisibilityChip accountID={1} householdID={10} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Household visibility: In household reports' }))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Fully visible' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Sharing options changed. Refresh the page, then choose again.')
  expect(screen.getByRole('button', { name: 'Household visibility: In household reports' })).toBeVisible()
})

it('says when a change was not saved', async () => {
  server.use(http.get(url, shared), http.put(url, offline))
  render(<AccountVisibilityChip accountID={1} householdID={10} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Household visibility: In household reports' }))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Not shared' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Not saved. Try again.')
  expect(screen.getByRole('button', { name: 'Household visibility: In household reports' })).toBeVisible()
})
