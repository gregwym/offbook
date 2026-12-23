import { fireEvent, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import { HouseholdSettingsPage } from './HouseholdSettingsPage'

describe('HouseholdSettingsPage smoke', () => {
  beforeEach(() => {
    resetStores()
    setHouseholdScope(10)
  })
  afterEach(() => vi.restoreAllMocks())

  it('renders household settings without a stuck loading state or error banner', async () => {
    renderPage(<HouseholdSettingsPage />)
    await expectHealthySmoke()
  })

  it('deletes the household it shows, and says so when that one is gone', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const asked: string[] = []
    server.use(http.delete('/api/v1/household', ({ request }) => {
      asked.push(new URL(request.url).search)
      return HttpResponse.json({ error: 'your household has changed; reload the page', code: 'HOUSEHOLD_CHANGED' }, { status: 409 })
    }))
    renderPage(<HouseholdSettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Delete household' }))
    expect(await screen.findByText(/your household has changed/)).toBeInTheDocument()
    await waitFor(() => expect(asked).toEqual(['?household_id=10']))
  })
})
