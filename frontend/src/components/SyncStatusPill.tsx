import { useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { isStale } from '../lib/syncAge'
import { signInDue, syncHold, syncQuiet } from '../lib/syncReminder'
import type { Account } from '../types/account'
import { LastSuccess } from './LastSuccess'
import { PartialBadge } from './PartialBadge'
import { TimeAgo } from './TimeAgo'

// SyncStatusPill renders a compact traffic-light indicator for a Plaid-linked
// account. Manual accounts (last_sync_status === null) render nothing — the
// issue spec is explicit that there's no pill for non-Plaid rows.
//
// `error` and `ok_with_errors` are click-to-expand so the message stays
// inline without blowing up the table row by default. `reauth_required` is
// a link to the Reauthorize action instead (#641) — the raw Plaid error tells
// the user nothing they can act on, and the fix lives in Settings.
//
// A paused connection, or a sign-in whose reminder is put off, reads neutral:
// neither urgent nor up to date (#1174).
export function SyncStatusPill({ account, now }: { account: Account; now?: () => number }) {
  const [open, setOpen] = useState(false)
  const status = account.last_sync_status
  if (status === null) return null

  const paused = !!account.sync_paused
  const nowMs = (now ?? Date.now)()
  const held = syncHold(account, nowMs)
  // Other failures keep saying so, paused or not.
  if (syncQuiet(account, nowMs)) {
    return (
      <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1">
        <Link
          to={RECONNECT_PATH}
          className="badge hover:underline"
          title={paused
            ? 'Auto-sync is paused. Resume it in Settings.'
            : 'This bank needs you to sign in again. You can reauthorize it in Settings before the reminder.'}
        >
          {paused ? 'Paused' : 'Not updating'}
        </Link>
        <span className="text-xs text-sub"><LastSuccess connection={account} delayed={held === 'delayed'} now={now} /></span>
      </span>
    )
  }

  // Access that ran out reads like a sync that was told to sign in again.
  const shown = signInDue(account, nowMs) ? 'reauth_required' : status
  const notice = shown === 'ok_with_errors' && account.holdings_notice
  const label = notice ? 'Holdings not updated' : pillLabel(shown, account.last_synced_at)
  const tone = pillTone(shown)
  if (shown === 'reauth_required') {
    const synced = account.last_complete_sync_at ?? account.last_synced_at
    return (
      <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1">
        <Link
          to={RECONNECT_PATH}
          className={`badge hover:underline ${tone}`}
          title="This bank stopped syncing until you sign in again. Reauthorize it in Settings."
        >
          <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${dotTone(shown)}`} />
          {label}
        </Link>
        {/* How old the balance is, also once the notice on top is closed. */}
        {synced && <span className="text-xs text-sub">Last sync <TimeAgo when={synced} now={now} /></span>}
      </span>
    )
  }
  const expandable = !!notice || (status === 'error' || status === 'ok_with_errors') && !!account.last_sync_error
  const stale = !held && isStale(status, account.last_synced_at, nowMs)

  return (
    <div className="inline-flex flex-col items-start gap-1">
      <div className="inline-flex flex-wrap items-center gap-1">
        {paused && <Link to={RECONNECT_PATH} className="badge hover:underline" title="Auto-sync is paused. Resume it in Settings.">Paused</Link>}
        <button
          type="button"
          disabled={!expandable}
          onClick={() => expandable && setOpen((v) => !v)}
          className={`badge ${tone} ${expandable ? 'hover:underline' : 'cursor-default'}`}
          aria-expanded={expandable ? open : undefined}
        >
          <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${dotTone(status)}`} />
          {label}
        </button>
        {stale && (
          <PartialBadge
            label="stale"
            title="No successful sync in over 3 days — the scheduled background sync may not be running for this item."
          />
        )}
      </div>
      {held && <span className="text-xs text-sub"><LastSuccess connection={account} delayed={held === 'delayed'} now={now} /></span>}
      {expandable && open && (
        <div className={`note max-w-xs wrap-anywhere whitespace-pre-wrap ${notice ? 'note-warn' : 'note-error'}`}>
          {notice || account.last_sync_error}
        </div>
      )}
    </div>
  )
}

function pillLabel(status: NonNullable<Account['last_sync_status']>, lastSyncedAt: string | null): ReactNode {
  switch (status) {
    case 'syncing':
      return 'Syncing…'
    case 'error':
      return 'Sync failed'
    case 'reauth_required':
      return 'Needs reauthorization'
    case 'never':
      return 'Not synced'
    case 'ok':
      return lastSyncedAt ? (
        <>Synced <TimeAgo when={lastSyncedAt} /></>
      ) : 'Synced'
    case 'ok_with_errors':
      return lastSyncedAt ? (
        <>Synced <TimeAgo when={lastSyncedAt} /> (errors)</>
      ) : 'Synced (errors)'
  }
}

function pillTone(status: NonNullable<Account['last_sync_status']>): string {
  switch (status) {
    case 'ok':
      return 'badge-gain'
    case 'ok_with_errors':
      return 'badge-warn'
    case 'syncing':
      return 'badge-warn'
    case 'error':
      return 'badge-loss'
    case 'reauth_required':
      return 'badge-warn'
    case 'never':
      return ''
  }
}

function dotTone(status: NonNullable<Account['last_sync_status']>): string {
  switch (status) {
    case 'ok':
      return 'bg-income'
    case 'ok_with_errors':
      return 'bg-series-3'
    case 'syncing':
      return 'bg-series-3'
    case 'error':
      return 'bg-loss'
    case 'reauth_required':
      return 'bg-series-3'
    case 'never':
      return 'bg-soft'
  }
}
