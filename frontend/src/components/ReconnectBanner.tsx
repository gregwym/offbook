import { AlertTriangle } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { listItems } from '../api/plaid'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import type { PlaidItem } from '../types/plaid'
import { TimeAgo } from './TimeAgo'

// ReconnectBanner (#641): a bank in reauth_required stops syncing until the
// user signs in again through Plaid Link, so every personal page says so —
// not just Settings — instead of quietly showing numbers that stopped
// updating. Refetches on navigation so a finished reconnect clears it.
// Settings itself hosts the Reauthorize button, so the banner stays out of it.
// A failed fetch renders nothing: this is a secondary signal and must never
// blank the page it sits on.
export function ReconnectBanner() {
  const { pathname } = useLocation()
  const [items, setItems] = useState<PlaidItem[]>([])
  const onSettings = pathname === '/settings'

  useEffect(() => {
    if (onSettings) return
    let cancelled = false
    listItems()
      .then((r) => {
        if (!cancelled) setItems(r.items.filter((it) => it.last_sync_status === 'reauth_required'))
      })
      .catch(() => {
        if (!cancelled) setItems([])
      })
    return () => {
      cancelled = true
    }
  }, [pathname, onSettings])

  if (onSettings || items.length === 0) return null

  const first = items[0]
  const name = first.institution_name ?? 'A linked bank'
  const title =
    items.length === 1 ? `${name} needs you to sign in again` : `${items.length} banks need you to sign in again`

  return (
    <div
      role="status"
      className="note note-warn mb-4 flex flex-col gap-3 sm:flex-row sm:items-center md:mb-6"
    >
      <AlertTriangle size={18} className="hidden shrink-0 text-warn sm:block" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <div className="font-medium">{title}</div>
        <div className="mt-0.5 text-warn">
          {items.length === 1 && first.last_synced_at ? (
            <>
              Last synced <TimeAgo when={first.last_synced_at} />.{' '}
            </>
          ) : null}
          Balances and transactions from {items.length === 1 ? 'it' : 'them'} stop updating until you reauthorize.
        </div>
      </div>
      <Link
        to={RECONNECT_PATH}
        className="btn btn-primary shrink-0"
      >
        Reauthorize
      </Link>
    </div>
  )
}
