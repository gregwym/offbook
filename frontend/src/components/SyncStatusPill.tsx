import { useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { isStale } from '../lib/syncAge'
import type { Account } from '../types/account'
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
export function SyncStatusPill({ account, now }: { account: Account; now?: () => number }) {
  const [open, setOpen] = useState(false)
  const status = account.last_sync_status
  if (status === null) return null

  const notice = status === 'ok_with_errors' && account.holdings_notice
  const label = notice ? 'Holdings not updated' : pillLabel(status, account.last_synced_at)
  const tone = pillTone(status)
  if (status === 'reauth_required') {
    return (
      <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1">
        <Link
          to={RECONNECT_PATH}
          className={`badge hover:underline ${tone}`}
          title="This bank stopped syncing until you sign in again. Reauthorize it in Settings."
        >
          <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${dotTone(status)}`} />
          {label}
        </Link>
        {/* How old the balance is, also once the notice on top is closed. */}
        {account.last_synced_at && <span className="text-xs text-sub">Last sync <TimeAgo when={account.last_synced_at} now={now} /></span>}
      </span>
    )
  }
  const expandable = !!notice || (status === 'error' || status === 'ok_with_errors') && !!account.last_sync_error
  const stale = isStale(status, account.last_synced_at, (now ?? Date.now)())

  return (
    <div className="inline-flex flex-col items-start gap-1">
      <div className="inline-flex items-center gap-1">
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
