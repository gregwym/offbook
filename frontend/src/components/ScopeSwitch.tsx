import { useLocation, useNavigate } from 'react-router-dom'
import { pathForBookSwitch, searchAfterBookSwitch } from '../lib/bookRoutes'
import { forgetAccountFilters } from '../lib/keptViews'
import { BACK_TO_TAB } from '../lib/keptScroll'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'
import { Segmented } from './Segmented'

const OPTIONS = [
  { value: SCOPE_PERSONAL, label: 'Personal' },
  { value: SCOPE_HOUSEHOLD, label: 'Household' },
] as const

// ScopeSwitch is the one-click Personal / Household choice in the page header.
// It shows the chosen book in the page at once and saves the choice in the
// background; the URL is replaced, never pushed, so a switch adds no history
// step and keeps the page, its time, view and scroll position.
export function ScopeSwitch() {
  const active = useScopeStore((s) => s.active)
  const available = useScopeStore((s) => s.available)
  const householdId = useScopeStore((s) => s.householdId)
  const setScope = useScopeStore((s) => s.setScope)
  const userId = useAuthStore((s) => s.user?.id)
  const location = useLocation()
  const navigate = useNavigate()
  if (!available.includes(SCOPE_HOUSEHOLD) || householdId == null) return null

  const switchTo = (next: Scope) => {
    if (next === active) return
    // An account filter from the book being left stays out of its remembered
    // view as well as the address.
    forgetAccountFilters(userId)
    // Show the chosen book now. The save is remembered in the background.
    void setScope(next)
    const to = pathForBookSwitch(next, location.pathname)
    const search = searchAfterBookSwitch(location.pathname, location.search)
    if (to !== location.pathname || search !== location.search) {
      navigate(`${to}${search}`, {
        replace: true,
        state: { ...(location.state as object | null), ...BACK_TO_TAB, skipScroll: true },
      })
    }
  }

  return (
    <span className="inline-flex shrink-0 items-center">
      <Segmented label="Book" value={active} options={OPTIONS} onChange={switchTo} />
    </span>
  )
}

