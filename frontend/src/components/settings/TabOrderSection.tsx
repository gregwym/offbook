import { ArrowDown, ArrowUp, Lock } from 'lucide-react'
import { useState } from 'react'
import {
  isDefaultNavOrder,
  moveNavItem,
  orderNavItems,
  PINNED_NAV_KEY,
  PHONE_BAR_COUNT,
  resetNavOrder,
  useNavOrder,
  type NavItem,
} from '../../lib/navigation'
import { useAuthStore } from '../../store/authStore'
import { useScopeStore } from '../../store/scopeStore'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../../types/scope'
import { Segmented } from '../Segmented'
import { SettingsCard } from './SettingsCard'

const BOOK_OPTIONS = [
  { value: SCOPE_PERSONAL, label: 'Personal' },
  { value: SCOPE_HOUSEHOLD, label: 'Household' },
] as const

// TabOrderSection lets a person choose the order of the sidebar and phone bar
// tabs for each book. The choice lives on this device, like the theme.
export function TabOrderSection() {
  const userId = useAuthStore((s) => s.user?.id)
  const activeScope = useScopeStore((s) => s.active)
  const available = useScopeStore((s) => s.available)
  const hasHousehold = available.includes(SCOPE_HOUSEHOLD)
  const [chosen, setChosen] = useState<Scope>(activeScope === SCOPE_HOUSEHOLD ? SCOPE_HOUSEHOLD : SCOPE_PERSONAL)
  const scope: Scope = hasHousehold ? chosen : SCOPE_PERSONAL
  const order = useNavOrder(userId, scope)
  const items = orderNavItems(scope, order)
  const movable = items.filter((item) => item.key !== PINNED_NAV_KEY)
  const isDefault = isDefaultNavOrder(order, scope)
  const docked = items.length > PHONE_BAR_COUNT + 1 ? PHONE_BAR_COUNT : items.length

  return (
    <SettingsCard
      title="Tab order"
      sub="Choose the order of your tabs. Saved on this device."
      action={(
        <button
          type="button"
          className="btn btn-sm btn-ghost"
          disabled={isDefault}
          onClick={() => resetNavOrder(userId, scope)}
        >
          Reset to default
        </button>
      )}
    >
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
            userId={userId}
            scope={scope}
            divider={index === docked - 1 && items.length > docked}
          />
        ))}
      </ul>
    </SettingsCard>
  )
}

function TabOrderRow({ item, position, movableCount, userId, scope, divider }: {
  item: NavItem
  position: number
  movableCount: number
  userId: number | null | undefined
  scope: Scope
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
              disabled={position <= 0}
              onClick={() => moveNavItem(userId, scope, item.key, -1)}
            >
              <ArrowUp size={16} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="icon-btn"
              aria-label={`Move ${item.label} down`}
              disabled={position < 0 || position >= movableCount - 1}
              onClick={() => moveNavItem(userId, scope, item.key, 1)}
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
