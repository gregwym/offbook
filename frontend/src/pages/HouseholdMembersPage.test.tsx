import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import { HouseholdMembersPage } from './HouseholdMembersPage'

describe('HouseholdMembersPage smoke', () => {
  beforeEach(() => {
    resetStores()
    setHouseholdScope(10)
  })
  afterEach(() => vi.unstubAllGlobals())

  it('renders the member list without a stuck loading state or error banner', async () => {
    renderPage(<HouseholdMembersPage />)
    await expectHealthySmoke()
  })

  it.each(['https', 'plain http'])('copies an invite as a link over %s', async (over) => {
    const wanted = `${window.location.origin}/invite#abc123`
    const copied: string[] = []
    // Plain http has no Clipboard API; the older command copies the selection.
    vi.stubGlobal('navigator', Object.create(navigator, {
      clipboard: { value: over === 'https' ? { writeText: async (text: string) => { copied.push(text) } } : undefined },
    }))
    document.execCommand = () => {
      const field = document.activeElement as HTMLInputElement
      copied.push(field.value.slice(field.selectionStart ?? 0, field.selectionEnd ?? 0))
      return true
    }
    server.use(http.post('*/api/v1/household/invites', () => HttpResponse.json({
      data: { token: 'abc123', invite: { id: 1, household_id: 10, role: 'contributor', created_by: 1, expires_at: '2027-01-01T00:00:00Z', created_at: '2026-12-25T00:00:00Z' } },
    }, { status: 201 })))
    renderPage(<HouseholdMembersPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Invite member' }))
    fireEvent.click(screen.getByRole('button', { name: 'Create invite' }))
    expect(await screen.findByLabelText('Invite link')).toHaveValue(wanted)
    fireEvent.click(screen.getByRole('button', { name: 'Copy link' }))
    expect(await screen.findByRole('button', { name: 'Copied' })).toBeVisible()
    expect(copied).toEqual([wanted])
  })
})
