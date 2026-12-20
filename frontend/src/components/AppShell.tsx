import {
  Home,
  LayoutDashboard,
  LogOut,
  Menu,
  PiggyBank,
  Receipt,
  Settings,
  Target,
  Users,
  Wallet,
  X,
} from 'lucide-react'
import { useEffect, useLayoutEffect, useState } from 'react'
import { Navigate, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom'
import { HouseholdJoinModal } from './HouseholdJoinModal'
import { OffbookMark } from './OffbookMark'
import { ReconnectBanner } from './ReconnectBanner'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'
import { bookForPath, pathForBookSwitch, personalPathForHouseholdPath } from '../lib/bookRoutes'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'

type NavItem = { to: string; label: string; icon: typeof LayoutDashboard }

// Personal-scope routes — mutually exclusive with HOUSEHOLD_NAV per
// .claude/rules/frontend.md (sidebar renders only the active scope's list).
// v6 §07 names exactly six surfaces here. "Connect Bank" + "Import"
// folded into /accounts/add; "Rules" lives within the Transactions flow
// (create-from-row) rather than a top-level entry; "AI Advisor" deferred
// — provider config lives in Settings. "Investments" dissolved per
// ADR-0013 — allocation lives on Insights, holdings on Accounts, trades
// in Transactions (#268).
const PERSONAL_NAV: NavItem[] = [
  { to: '/insights',      label: 'Insights',      icon: LayoutDashboard },
  { to: '/accounts',      label: 'Accounts',      icon: Wallet },
  { to: '/transactions',  label: 'Transactions',  icon: Receipt },
  { to: '/budgets',       label: 'Budgets',       icon: Target },
  { to: '/savings-goals', label: 'Goals',         icon: PiggyBank },
  { to: '/settings',      label: 'Settings',      icon: Settings },
]

// Household-scope routes — all under /h/* (frontend rule). Only rendered when
// the user has an active membership AND has picked household scope.
// AI Advisor is deferred in v6 (mirrors personal scope — provider config
// lives in Settings), so there's no household AI nav entry.
const HOUSEHOLD_NAV: NavItem[] = [
  { to: '/h/insights',  label: 'Insights',     icon: LayoutDashboard },
  { to: '/h/budgets',   label: 'Budgets',      icon: Target },
  { to: '/h/goals',     label: 'Goals',        icon: PiggyBank },
  { to: '/h/members',   label: 'Members',      icon: Users },
  { to: '/h/settings',  label: 'Settings',     icon: Settings },
]

export function AppShell() {
  const { active, available, householdId, hydrated, loading, error, hydrate, setScope, syncActive } = useScopeStore()
  const signout = useAuthStore((s) => s.signout)
  const navigate = useNavigate()
  const { pathname } = useLocation()

  // The URL names the book this page belongs to. A household URL is usable
  // only when /me/scope lists the household book AND gives its id; everyone
  // else lands on the personal safe entry without mounting the household page.
  const routeScope = bookForPath(pathname)
  const householdAllowed = available.includes(SCOPE_HOUSEHOLD) && householdId != null
  const householdUnavailable = routeScope === SCOPE_HOUSEHOLD && !householdAllowed
  const effective: Scope = householdUnavailable ? SCOPE_PERSONAL : routeScope

  useLayoutEffect(() => {
    if (!window.location.hash) window.scrollTo(0, 0)
  }, [pathname])

  useEffect(() => {
    if (!hydrated) {
      void hydrate()
    }
  }, [hydrated, hydrate])

  // Page hooks read scopeStore.active. Flip it only after the availability
  // check above, before mounting the page, and never write /me/scope here.
  useLayoutEffect(() => {
    if (!hydrated || householdUnavailable) return
    if (active !== effective) syncActive(effective)
  }, [hydrated, householdUnavailable, active, effective, syncActive])

  const [joinOpen, setJoinOpen] = useState(false)
  const [drawerOpen, setDrawerOpen] = useState(false)
  const closeDrawer = () => setDrawerOpen(false)

  const handleSignout = async () => {
    await signout()
    navigate('/signin', { replace: true })
  }

  const handleSwitch = async (next: Scope) => {
    if (next === effective) return
    const view = await setScope(next)
    if (!view || view.active === effective) return
    navigate(pathForBookSwitch(view.active, pathname))
  }

  // Wait for /me/scope before committing to a book or rendering any page so
  // a delayed scope response cannot flash or query the wrong book. A failed
  // first lookup stays on this gate with a manual Retry; nothing loads until
  // the requested book can be verified.
  if (!hydrated) {
    if (error && !loading) {
      return (
        <div className="flex h-screen w-screen items-center justify-center bg-gray-50 px-4">
          <div role="alert" className="max-w-sm rounded-lg border border-gray-200 bg-surface p-6 text-center">
            <p className="text-sm font-medium text-gray-900">Couldn't load your books</p>
            <p className="mt-1 text-xs text-gray-500">
              We couldn't check which books are available. Try again.
            </p>
            <button
              type="button"
              onClick={() => void hydrate()}
              className="mt-4 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700"
            >
              Retry
            </button>
          </div>
        </div>
      )
    }
    return (
      <div className="flex h-screen w-screen items-center justify-center bg-gray-50 text-sm text-gray-400">
        Loading…
      </div>
    )
  }

  if (householdUnavailable) {
    return <Navigate to={personalPathForHouseholdPath(pathname)} replace />
  }

  const pageReady = active === effective
  const items = effective === SCOPE_HOUSEHOLD ? HOUSEHOLD_NAV : PERSONAL_NAV
  const canSwitch = available.includes(SCOPE_HOUSEHOLD)

  const sidebar = (
    <>
      <div className="flex items-center justify-between px-6 py-5">
        <span className="inline-flex items-center gap-2 text-lg font-semibold text-gray-900">
          <OffbookMark size={28} />
          Offbook
        </span>
        {/* Close button only visible inside the mobile drawer. */}
        <button
          type="button"
          onClick={() => setDrawerOpen(false)}
          aria-label="Close menu"
          className="-mr-2 inline-flex h-11 w-11 items-center justify-center rounded-md text-gray-500 hover:bg-gray-100 hover:text-gray-900 md:hidden"
        >
          <X size={20} />
        </button>
      </div>
      {canSwitch ? (
        <ScopePicker active={effective} onChange={(next) => void handleSwitch(next)} />
      ) : (
        hydrated && <JoinCTA onClick={() => setJoinOpen(true)} />
      )}
      <nav className="flex-1 space-y-1 px-3 pb-4 overflow-y-auto">
        {items.map(({ to, label, icon: Icon }) => (
          <NavLink
            key={to}
            to={to}
            onClick={closeDrawer}
            className={({ isActive }) =>
              [
                // min-h-[44px] enforces the iOS HIG tap-target on mobile.
                // md:min-h-0 hands the height back to py-2 on desktop so
                // the sidebar isn't extra tall.
                'flex min-h-[44px] items-center gap-3 rounded-md px-3 py-2 text-sm font-medium transition md:min-h-0',
                isActive
                  ? 'bg-indigo-50 text-indigo-700'
                  : 'text-gray-600 hover:bg-gray-100 hover:text-gray-900',
              ].join(' ')
            }
          >
            <Icon size={18} />
            {label}
          </NavLink>
        ))}
      </nav>
      <div className="border-t border-gray-200 p-3">
        <button
          type="button"
          onClick={() => void handleSignout()}
          className="flex min-h-[44px] w-full items-center gap-2 rounded-md px-3 py-2 text-sm font-medium text-gray-600 hover:bg-gray-100 hover:text-gray-900 md:min-h-0"
        >
          <LogOut size={16} />
          Sign out
        </button>
      </div>
    </>
  )

  return (
    <div className="flex min-h-dvh bg-gray-50 [--app-header-height:3.8125rem] md:[--app-header-height:0px]">
      {/* Desktop sidebar (md+). Always visible, takes its slot in the flex row. */}
      <aside className="sticky top-0 hidden h-dvh w-60 shrink-0 flex-col self-start border-r border-gray-200 bg-surface md:flex">
        {sidebar}
      </aside>

      {/* Mobile drawer (< md). Conditionally rendered overlay + slide-in panel. */}
      {drawerOpen && (
        <>
          <div
            onClick={() => setDrawerOpen(false)}
            aria-hidden="true"
            className="fixed inset-0 z-40 bg-black/40 md:hidden"
          />
          <aside
            role="dialog"
            aria-modal="true"
            aria-label="Navigation"
            className="fixed inset-y-0 left-0 z-50 flex w-64 max-w-[80vw] flex-col border-r border-gray-200 bg-surface shadow-xl md:hidden"
          >
            {sidebar}
          </aside>
        </>
      )}

      {/* The document scrolls vertically. Clip stray horizontal overflow
          without creating another scroll container for sticky elements. */}
      <main className="relative min-w-0 flex-1 overflow-x-clip">
        {/* Mobile top bar with hamburger + brand. Hidden md+ since the
            sidebar already shows the brand. */}
        <div className="sticky top-0 z-30 flex h-(--app-header-height) items-center gap-2 border-b border-gray-200 bg-surface px-3 md:hidden">
          <button
            type="button"
            onClick={() => setDrawerOpen(true)}
            aria-label="Open menu"
            aria-expanded={drawerOpen}
            className="inline-flex h-11 w-11 items-center justify-center rounded-md text-gray-700 hover:bg-gray-100"
          >
            <Menu size={22} />
          </button>
          <span className="inline-flex items-center gap-2 text-base font-semibold text-gray-900">
            <OffbookMark size={24} />
            Offbook
          </span>
        </div>
        {/* Tighter horizontal padding on mobile so narrow viewports actually
            get usable width. The mx-auto + max-w-6xl still caps wide layouts. */}
        <div className="mx-auto max-w-6xl px-4 py-4 md:px-8 md:py-8">
          {pageReady ? (
            <>
              {/* Plaid surfaces are personal-scope only (AGENTS.md), so the
                  reconnect prompt is too (#641). */}
              {effective === SCOPE_PERSONAL && <ReconnectBanner />}
              {/* Keying by book remounts the page on a switch so an open
                  form or late response from the previous book is dropped. */}
              <Outlet key={effective} />
            </>
          ) : (
            <div className="flex h-full min-h-[60vh] items-center justify-center text-sm text-gray-400">
              Loading…
            </div>
          )}
        </div>
      </main>
      {joinOpen && <HouseholdJoinModal onClose={() => setJoinOpen(false)} />}
    </div>
  )
}

// JoinCTA replaces the scope picker when the user belongs to no household.
// Clicking it opens the create-or-join modal. Once a membership exists,
// the regular two-pill switcher renders instead.
function JoinCTA({ onClick }: { onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="mx-3 mb-3 flex w-[calc(100%-1.5rem)] items-center gap-2 rounded-md border border-dashed border-indigo-300 bg-indigo-50/50 px-3 py-2 text-left text-xs text-indigo-700 hover:bg-indigo-50"
    >
      <Home size={14} className="shrink-0" />
      <span className="leading-tight">
        <span className="font-medium block">Create or join</span>
        <span className="text-[10px] text-indigo-500">a household</span>
      </span>
    </button>
  )
}

// ScopePicker is a binary toggle between personal (👤) and household (🏠).
// Hidden when the user has no household membership.
function ScopePicker({ active, onChange }: { active: Scope; onChange: (s: Scope) => void }) {
  const opts: Array<{ key: Scope; emoji: string; label: string }> = [
    { key: SCOPE_PERSONAL,  emoji: '\u{1F464}', label: 'Personal' },
    { key: SCOPE_HOUSEHOLD, emoji: '\u{1F3E0}', label: 'Household' },
  ]
  return (
    <div className="mx-3 mb-3 flex rounded-md border border-gray-200 bg-gray-50 p-1">
      {opts.map((o) => (
        <button
          key={o.key}
          type="button"
          onClick={() => onChange(o.key)}
          aria-pressed={active === o.key}
          className={[
            'min-h-[44px] flex-1 rounded px-2 py-1 text-xs font-medium transition md:min-h-0',
            active === o.key
              ? 'bg-surface text-gray-900 shadow-sm'
              : 'text-gray-500 hover:text-gray-700',
          ].join(' ')}
        >
          <span className="mr-1">{o.emoji}</span>
          {o.label}
        </button>
      ))}
    </div>
  )
}
