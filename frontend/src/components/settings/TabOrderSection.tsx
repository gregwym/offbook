import { ArrowDown, ArrowUp, Lock } from 'lucide-react'
import { useState } from 'react'
import {
  isDefaultNavOrder,
  movedNavOrder,
  orderNavItems,
  PINNED_NAV_KEY,
  PHONE_BAR_COUNT,
  type NavItem,
  type NavKey,
} from '../../lib/navigation'
import { errMsg } from '../../lib/errors'
import { useAccountViews, useAccountViewsStore, useNavOrder } from '../../store/accountViewsStore'
import { useAuthStore } from '../../store/authStore'
import { useScopeStore } from '../../store/scopeStore'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../../types/scope'
import { LoadFailed } from '../LoadFailed'
import { Segmented } from '../Segmented'
import { SettingsCard } from './SettingsCard'

const BOOK_OPTIONS = [
  { value: SCOPE_PERSONAL, label: 'Personal' },
  { value: SCOPE_HOUSEHOLD, label: 'Household' },
] as const

// TabOrderSection lets a person choose the order of the sidebar and phone bar
// tabs for each book. The choice belongs to their account, so every device
// signed in as them sees the same order.
export function TabOrderSection() {
  const userId = useAuthStore((s) => s.user?.id)
  const available = useScopeStore((s) => s.available)
  const hasHousehold = available.includes(SCOPE_HOUSEHOLD)
  // The order being edited starts on Personal, whichever book is open now.
  const [chosen, setChosen] = useState<Scope>(SCOPE_PERSONAL)
  const scope: Scope = hasHousehold ? chosen : SCOPE_PERSONAL
  const views = useAccountViews(userId)
  const order = useNavOrder(userId, scope)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const items = orderNavItems(scope, order)
  const movable = items.filter((item) => item.key !== PINNED_NAV_KEY)
  const isDefault = isDefaultNavOrder(order, scope)
  const docked = items.length > PHONE_BAR_COUNT + 1 ? PHONE_BAR_COUNT : items.length

  const changeOrder = async (next: NavKey[] | null) => {
    if (userId == null || busy) return
    setBusy(true)
    setError(null)
    try {
      await useAccountViewsStore.getState().setNavOrder(userId, scope, next)
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <SettingsCard
      title="Tab order"
      sub="Choose the order of your tabs. Saved to your account."
      action={(
        <button
          type="button"
          className="btn btn-sm btn-ghost"
          disabled={!views.ready || busy || isDefault}
          onClick={() => void changeOrder(null)}
        >
          Reset to default
        </button>
      )}
    >
      {error && <p role="alert" className="note note-error mb-3">{error}</p>}
      {!views.ready ? (
        views.status === 'error' ? (
          <LoadFailed what="tab order" retry={views.retry} />
        ) : (
          <p role="status" className="empty">Loading…</p>
        )
      ) : (
        <>
          {hasHousehold && (
            <div className="mb-3 flex items-center justify-between gap-3">
              <span className="text-sm text-sub">Tabs for</span>
              <Segmented label="Book for tab order" value={scope} options={BOOK_OPTIONS} onChange={setChosen} />
            </div>
          )}
          <ul aria-label="Tab order" className="flex flex-col">
            {items.map((item, index) => (
              <TabOrderRow
                key={item.key}
                item={item}
                position={movable.findIndex((row) => row.key === item.key)}
                movableCount={movable.length}
                busy={busy}
                onMove={(direction) => void changeOrder(movedNavOrder(order, scope, item.key, direction))}
                divider={index === docked - 1 && items.length > docked}
              />
            ))}
          </ul>
        </>
      )}
    </SettingsCard>
  )
}

function TabOrderRow({ item, position, movableCount, busy, onMove, divider }: {
  item: NavItem
  position: number
  movableCount: number
  busy: boolean
  onMove: (direction: -1 | 1) => void
  divider: boolean
}) {
  const Icon = item.icon
  return (
    <>
      <li className="flex min-h-11 items-center gap-3 rounded-lg px-2 py-1.5">
        <Icon size={17} className="shrink-0 text-sub" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate text-sm font-medium text-body">{item.label}</span>
        {item.key === PINNED_NAV_KEY ? (
          <span className="flex items-center gap-1.5 text-xs text-sub">
            <Lock size={13} aria-hidden="true" /> Always last
          </span>
        ) : (
          <span className="flex items-center gap-1">
            <button
              type="button"
              className="icon-btn"
              aria-label={`Move ${item.label} up`}
              disabled={busy || position <= 0}
              onClick={() => onMove(-1)}
            >
              <ArrowUp size={16} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="icon-btn"
              aria-label={`Move ${item.label} down`}
              disabled={busy || position < 0 || position >= movableCount - 1}
              onClick={() => onMove(1)}
            >
              <ArrowDown size={16} aria-hidden="true" />
            </button>
          </span>
        )}
      </li>
      {divider && (
        <li role="presentation" className="flex items-center gap-2 px-2 py-1.5 text-[0.6875rem] font-medium uppercase tracking-wide text-soft">
          <hr className="flex-1 border-line" />
          First {PHONE_BAR_COUNT} show in the phone bar
          <hr className="flex-1 border-line" />
        </li>
      )}
    </>
  )
}
