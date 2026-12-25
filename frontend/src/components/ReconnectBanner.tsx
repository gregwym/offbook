import { Unplug, X } from 'lucide-react'
import { Link, useLocation } from 'react-router-dom'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { useReconnectStore } from '../store/reconnectStore'
import { useScopeStore } from '../store/scopeStore'
import { SCOPE_PERSONAL } from '../types/scope'
import { DateDisplay } from './DateDisplay'

// ReconnectBanner (#641) says under the title of every personal page that a
// bank stopped updating until the user signs in to it again. Closing it lasts
// until another bank stops (#1098); the account keeps saying it in the list.
// The linked institutions have the button for it, so it stays out of there.
export function ReconnectBanner() {
  const { pathname } = useLocation()
  const personal = useScopeStore((s) => s.active === SCOPE_PERSONAL)
  const { waiting, closed, close } = useReconnectStore()
  if (!personal || pathname === RECONNECT_PATH || waiting.every((it) => closed.includes(it.id))) return null

  const [first] = waiting
  return (
    <div role="status" className="note note-warn mb-4 flex min-h-10 items-center gap-2.5 py-0 pr-1.5 text-[0.8125rem] md:mb-5">
      <Unplug size={16} aria-hidden="true" className="shrink-0 max-sm:hidden" />
      <span className="min-w-0 flex-1 truncate py-2">
        {waiting.length > 1 ? `${waiting.length} banks stopped updating`
          : <>{first.institution_name ?? 'A linked bank'} · {first.last_synced_at ? <>Last sync <DateDisplay value={localDay(first.last_synced_at)} /></> : 'Not updating'}</>}
      </span>
      <Link to={RECONNECT_PATH} className="link inline-flex min-h-10 shrink-0 items-center px-1">Reconnect</Link>
      <button type="button" onClick={close} aria-label="Close" className="icon-btn shrink-0"><X size={16} /></button>
    </div>
  )
}

// The day where the user is.
function localDay(at: string): string {
  const date = new Date(at)
  return [date.getFullYear(), date.getMonth() + 1, date.getDate()].map((n) => String(n).padStart(2, '0')).join('-')
}
