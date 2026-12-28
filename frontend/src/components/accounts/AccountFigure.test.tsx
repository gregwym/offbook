// #1174: a paused connection, or a put-off sign-in, does not urge the owner to
// check it from the account's figure either.
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it } from 'vitest'
import { account1 } from '../../test/fixtures'
import type { Account } from '../../types/account'
import { AccountFigure } from './AccountFigure'

describe('AccountFigure without holdings', () => {
  const show = (over: Partial<Account>) => {
    render(<MemoryRouter><AccountFigure account={{ ...account1, holdings_pending: true, ...over }} /></MemoryRouter>)
    return screen.getByRole('link', { name: 'Check connection' }).parentElement
  }

  it.each<[string, Partial<Account>]>([
    ['paused', { last_sync_status: 'ok', sync_paused: true }],
    ['paused and stopped', { last_sync_status: 'reauth_required', sync_paused: true }],
    ['waiting out its delay', { last_sync_status: 'reauth_required', reauth_reminder_days: 30, last_complete_sync_at: new Date().toISOString() }],
    ['past its access date and waiting', { last_sync_status: 'ok', consent_expires_at: new Date(Date.now() - 3_600_000).toISOString(), reauth_reminder_days: 30, last_complete_sync_at: new Date().toISOString() }],
  ])('says so calmly while the connection is %s', (_, over) => {
    expect(show(over)).not.toHaveClass('text-warn')
  })

  it.each<[string, Partial<Account>]>([
    ['the sign-in is due', { last_sync_status: 'reauth_required' }],
    ['something else failed while paused', { last_sync_status: 'error', sync_paused: true }],
  ])('keeps the warning when %s', (_, over) => {
    expect(show(over)).toHaveClass('text-warn')
  })
})
