import { Unplug, X } from 'lucide-react'
import type { ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { bookForPath } from '../lib/bookRoutes'
import { consentOf } from '../lib/plaidConsent'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { localDay } from '../lib/today'
import { expiringKey, stoppedKey, useReconnectStore } from '../store/reconnectStore'
import type { PlaidItem } from '../types/plaid'
import { SCOPE_PERSONAL } from '../types/scope'
import { DateDisplay } from './DateDisplay'

// ReconnectBanner (#641) says under the title of every personal page that a
// bank stopped updating until the user signs in to it again, or, when none
// did, that one is about to (#875). Closing it lasts until another bank stops
// (#1098); the account keeps saying it in the list. The linked institutions
// have the button for it, so it stays out of there.
export function ReconnectBanner() {
  const { pathname } = useLocation()
  // Personal pages keep showing the notice while Household is the chosen book
  // around Accounts, Transactions and Settings.
  const personal = bookForPath(pathname) === SCOPE_PERSONAL
  const { waiting, expiring, closed, close } = useReconnectStore()
  if (!personal || pathname === RECONNECT_PATH) return null

  const stopped = waiting.map(stoppedKey), ending = expiring.map(expiringKey)
  const isOpen = (keys: typeof closed) => keys.some((key) => !closed.includes(key))
  if (!isOpen(stopped) && !isOpen(ending)) return null
  const [banks, keys, several] = isOpen(stopped)
    ? [waiting, stopped, 'banks stopped updating'] as const
    : [expiring, ending, 'banks need you to sign in again soon'] as const
  return (
    <div role="status" className="note note-warn mb-3 flex min-h-10 items-center gap-2.5 py-0 pr-1.5 text-[0.8125rem] md:mb-5">
      <Unplug size={16} aria-hidden="true" className="shrink-0 max-sm:hidden" />
      <span className="min-w-0 flex-1 truncate py-2">
        {banks.length > 1 ? `${banks.length} ${several}` : <>{banks[0].institution_name ?? 'A linked bank'} · {bankNote(banks[0])}</>}
      </span>
      <Link to={RECONNECT_PATH} className="link inline-flex min-h-10 shrink-0 items-center px-1">Reconnect</Link>
      <button type="button" onClick={() => close(keys)} aria-label="Close" className="icon-btn shrink-0"><X size={16} /></button>
    </div>
  )
}

function bankNote(it: PlaidItem): ReactNode {
  const consent = consentOf(it)
  if (consent?.state === 'expired') return <>Access expired <DateDisplay value={consent.day} /></>
  if (it.last_sync_status !== 'reauth_required' && consent) return <>Access expires <DateDisplay value={consent.day} /></>
  const synced = it.last_complete_sync_at ?? it.last_synced_at
  return synced ? <>Last sync <DateDisplay value={localDay(synced)} /></> : 'Not updating'
}
