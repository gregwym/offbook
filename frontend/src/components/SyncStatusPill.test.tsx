// Coverage for #365: the pill must render all six last_sync_status values
// (the type only used to declare four; ok_with_errors/reauth_required were
// silently falling through to a blank pill) and flag a Plaid-linked account
// as stale when it's gone quiet well past the hourly scheduler's cadence.
import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it } from 'vitest'
import { account1 } from '../test/fixtures'
import { syncNeedsNotice } from '../lib/syncAge'
import type { Account, SyncStatus } from '../types/account'
import { SyncStatusPill } from './SyncStatusPill'

const NOW = Date.parse('2026-07-10T00:00:00Z')
const now = () => NOW

function withStatus(status: SyncStatus, lastSyncedAt: string | null = null, lastSyncError: string | null = null) {
  return { ...account1, last_sync_status: status, last_synced_at: lastSyncedAt, last_sync_error: lastSyncError }
}

describe('SyncStatusPill', () => {
  it('renders nothing for a manual (non-Plaid) account', () => {
    const { container } = render(<SyncStatusPill account={account1} now={now} />)
    expect(container).toBeEmptyDOMElement()
  })

  it.each<[SyncStatus, string]>([
    ['never', 'Not synced'],
    ['syncing', 'Syncing…'],
    ['error', 'Sync failed'],
  ])('labels %s as %s', (status, expected) => {
    render(<SyncStatusPill account={withStatus(status)} now={now} />)
    expect(screen.getByText(expected)).toBeInTheDocument()
  })

  // #641: the reauth pill is a way to fix it, not a raw-error expander.
  it('links a reauth_required account to the Settings reconnect action', () => {
    render(
      <MemoryRouter>
        <SyncStatusPill
          account={withStatus('reauth_required', '2026-07-08T00:00:00Z', 'ITEM_LOGIN_REQUIRED: login changed')}
          now={now}
        />
      </MemoryRouter>,
    )
    const link = screen.getByRole('link', { name: /Needs reauthorization/ })
    expect(link).toHaveAttribute('href', '/settings/institutions')
    expect(screen.queryByText(/ITEM_LOGIN_REQUIRED/)).not.toBeInTheDocument()
  })

  it('explains skipped holdings inline without calling the sync a failure', () => {
    const account = { ...withStatus('ok_with_errors'), holdings_notice: 'SYN: Plaid reported different quantities.' }
    render(<SyncStatusPill account={account} now={now} />)
    fireEvent.click(screen.getByRole('button', { name: 'Holdings not updated' }))
    expect(screen.getByText(account.holdings_notice)).toBeVisible()
    expect(screen.queryByText(/errors|retry/i)).toBeNull()
  })

  it('labels ok_with_errors distinctly from a clean ok sync', () => {
    render(<SyncStatusPill account={withStatus('ok_with_errors', '2026-07-09T23:00:00Z')} now={now} />)
    expect(screen.getByText(/errors/)).toBeInTheDocument()
  })

  it('is not flagged stale just after a fresh ok sync', () => {
    render(<SyncStatusPill account={withStatus('ok', '2026-07-09T23:00:00Z')} now={now} />)
    expect(screen.queryByText('stale')).not.toBeInTheDocument()
  })

  it('flags an ok-status item stale after 3+ days of silence', () => {
    render(<SyncStatusPill account={withStatus('ok', '2026-07-06T00:00:00Z')} now={now} />)
    expect(screen.getByText('stale')).toBeInTheDocument()
  })

  it('flags a stale ok_with_errors item too', () => {
    render(<SyncStatusPill account={withStatus('ok_with_errors', '2026-07-01T00:00:00Z')} now={now} />)
    expect(screen.getByText('stale')).toBeInTheDocument()
  })

  it('does not pile a stale flag onto an already-erroring item', () => {
    render(<SyncStatusPill account={withStatus('error', '2026-07-01T00:00:00Z', 'boom')} now={now} />)
    expect(screen.queryByText('stale')).not.toBeInTheDocument()
  })

  it('expands the error detail for ok_with_errors on click', () => {
    render(
      <SyncStatusPill
        account={withStatus('ok_with_errors', '2026-07-09T23:00:00Z', '2 rows failed to import')}
        now={now}
      />,
    )
    expect(screen.queryByText('2 rows failed to import')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button'))
    expect(screen.getByText('2 rows failed to import')).toBeInTheDocument()
  })

  // #1174: a paused or put-off connection is neither urgent nor up to date.
  const connection = (status: SyncStatus, over: Partial<Account>) => ({ ...withStatus(status, '2026-07-09T23:00:00Z'), last_complete_sync_at: '2026-07-02T00:00:00Z', ...over })
  const showPill = (account: Account) => render(<MemoryRouter><SyncStatusPill account={account} now={now} /></MemoryRouter>)

  it.each<SyncStatus>(['ok', 'never', 'reauth_required'])('says a paused %s connection is paused, with no warning', (status) => {
    showPill(connection(status, { sync_paused: true, last_synced_at: '2026-07-01T00:00:00Z' }))
    const pill = screen.getByRole('link', { name: 'Paused' })
    expect(pill).toHaveAttribute('href', '/settings/institutions')
    expect(pill).not.toHaveClass('badge-warn')
    expect(screen.getByText(/Last successful sync/)).toBeInTheDocument()
    expect(screen.queryByText(/stale|Needs reauthorization|Synced/)).toBeNull()
  })

  it.each<SyncStatus>(['error', 'ok_with_errors'])('still says what else is wrong with a paused %s connection', (status) => {
    showPill(connection(status, { sync_paused: true, last_synced_at: '2026-07-01T00:00:00Z' }))
    expect(screen.getByText('Paused')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: status === 'error' ? 'Sync failed' : /errors/ })).toBeInTheDocument()
    expect(screen.queryByText('stale')).toBeNull()
  })

  it('waits the whole delay before asking for a new sign-in', () => {
    // Exactly seven times 24 hours is not past the delay yet.
    showPill(connection('reauth_required', { reauth_reminder_days: 7, last_complete_sync_at: '2026-07-03T00:00:00Z' }))
    expect(screen.getByRole('link', { name: 'Not updating' })).not.toHaveClass('badge-warn')
    expect(screen.getByText(/Reminder after/)).toBeInTheDocument()
    expect(screen.queryByText(/Needs reauthorization/)).toBeNull()
  })

  it.each<[string, Partial<Account>]>([
    ['the delay has passed', { reauth_reminder_days: 7, last_complete_sync_at: '2026-07-02T23:59:00Z' }],
    ['the delay is 0', { reauth_reminder_days: 0 }],
    ['nothing has synced in full', { reauth_reminder_days: 30, last_complete_sync_at: null }],
  ])('asks for a new sign-in when %s', (_, over) => {
    showPill(connection('reauth_required', over))
    expect(screen.getByRole('link', { name: 'Needs reauthorization' })).toHaveClass('badge-warn')
  })

  it('gives a delay too long for a date in days', () => {
    showPill(connection('reauth_required', { reauth_reminder_days: 9_000_000_000_000 }))
    expect(screen.getByText(/Reminder after 9000000000000 days/)).toBeInTheDocument()
  })

  it('gives a paused connection a place in its account row', () => {
    expect(syncNeedsNotice(connection('ok', { sync_paused: true }), NOW)).toBe(true)
    expect(syncNeedsNotice(connection('ok', {}), NOW)).toBe(false)
  })

  // Access that ran out needs a sign-in even while the last sync says ok.
  const lapsed = (status: SyncStatus, over: Partial<Account>) =>
    connection(status, { consent_expires_at: '2026-07-09T00:00:00Z', last_complete_sync_at: '2026-07-08T00:00:00Z', ...over })

  it('reads not updating, with the reminder date, until the delay has passed', () => {
    showPill(lapsed('ok', { reauth_reminder_days: 7 }))
    expect(screen.getByRole('link', { name: 'Not updating' })).not.toHaveClass('badge-warn')
    expect(screen.getByText(/Last successful sync/)).toHaveTextContent(/Reminder after/)
    expect(screen.queryByText(/Synced|stale/)).toBeNull()
  })

  it('asks for a new sign-in once due, though the last sync said ok', () => {
    showPill(lapsed('ok', {}))
    expect(screen.getByRole('link', { name: 'Needs reauthorization' })).toHaveClass('badge-warn')
    expect(screen.queryByText(/Synced/)).toBeNull()
  })

  it('says a paused one is paused', () => {
    showPill(lapsed('ok', { sync_paused: true }))
    expect(screen.getByRole('link', { name: 'Paused' })).toBeInTheDocument()
    expect(screen.queryByText(/Synced/)).toBeNull()
  })

  it('keeps another failure and adds when the sign-in will be asked for', () => {
    showPill(lapsed('error', { reauth_reminder_days: 7 }))
    expect(screen.getByRole('button', { name: 'Sync failed' })).toBeInTheDocument()
    expect(screen.getByText(/Last successful sync/)).toHaveTextContent(/Reminder after/)
  })

  it('gives such an account a place in its row', () => {
    expect(syncNeedsNotice({ ...lapsed('ok', { reauth_reminder_days: 7 }), last_synced_at: '2026-07-09T23:00:00Z' }, NOW)).toBe(true)
    expect(syncNeedsNotice(connection('ok', { consent_expires_at: '2026-07-20T00:00:00Z' }), NOW)).toBe(false)
  })
})
