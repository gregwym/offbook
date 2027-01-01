import {
  ChevronDown,
  ChevronsUpDown,
  Ellipsis,
  LogOut,
  Palette,
  UserPlus,
  UserRound,
  UsersRound,
} from 'lucide-react'
import { type MouseEvent, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Link, Navigate, Outlet, useLocation, useNavigate, useNavigationType } from 'react-router-dom'
import { HouseholdCreateModal } from './HouseholdCreateModal'
import { Menu, type MenuItem } from './Menu'
import { OffbookMark } from './OffbookMark'
import { UpdateAvailableToast } from './UpdateAvailableToast'
import { useOnReturn, useShownSince } from '../hooks/useAnswer'
import { updatedAt } from '../lib/updatedAt'
import { useAuthStore } from '../store/authStore'
import { useReconnectStore } from '../store/reconnectStore'
import { useScopeStore } from '../store/scopeStore'
import { BACK_TO_TAB, forgetPlaces, isBackToTab, keepScroll, visitPlace } from '../lib/keptScroll'
import { checkShared } from '../lib/readCache'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { bookForPath, isSettingsPath, pathForBookSwitch, personalPathForHouseholdPath } from '../lib/bookRoutes'
import { orderNavItems, PHONE_BAR_COUNT, type NavItem } from '../lib/navigation'
import { useAccountViews, useNavOrder } from '../store/accountViewsStore'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'

export function AppShell() {
  const { active, available, householdId, hydrated, earlier, loading, error, hydrate, setScope, syncActive } = useScopeStore()
  const user = useAuthStore((s) => s.user)
  const signout = useAuthStore((s) => s.signout)
  const navigate = useNavigate()
  const { pathname, key, state } = useLocation()
  const navigated = useNavigationType()

  // The URL names the book this page belongs to. A household URL is usable
  // only when /me/scope lists the household book AND gives its id; everyone
  // else lands on the personal safe entry without mounting the household page.
  // Settings belongs to no book, so the menu around it keeps the last one.
  const inSettings = isSettingsPath(pathname)
  const routeScope = inSettings ? active : bookForPath(pathname)
  const householdAllowed = available.includes(SCOPE_HOUSEHOLD) && householdId != null
  const effective: Scope = householdAllowed ? routeScope : SCOPE_PERSONAL
  const householdUnavailable = !inSettings && routeScope !== effective
  const navOrder = useNavOrder(user?.id, effective)
  const accountViews = useAccountViews(user?.id, { refreshOnMount: 'all' })

  // Another page starts at the top. The way back, or a tab, leads to where the
  // page was left.
  const last = useRef<{ pathname: string; key: string; place: string; stayed: boolean }>(null)
  useLayoutEffect(() => {
    const before = last.current?.pathname === pathname ? last.current : null
    const back = isBackToTab(state)
    const replaced = navigated === 'REPLACE' && before?.key !== key ? before?.key : undefined
    const place = visitPlace(key, pathname, { back, replaced })
    last.current = { pathname, key, place, stayed: replaced != null }
    if (!before && navigated !== 'POP' && !window.location.hash) window.scrollTo(0, 0)
  }, [pathname, key, state, navigated])
  useLayoutEffect(() => {
    const { place, stayed } = last.current!
    return keepScroll(place, document.scrollingElement ?? document.documentElement, window, stayed)
  }, [pathname, key])
  useEffect(() => forgetPlaces, [user?.id])
  useEffect(() => { window.history.scrollRestoration = 'manual' }, [])

  useEffect(() => {
    if (!hydrated || earlier) void hydrate()
  }, [hydrated, earlier, hydrate])
  useOnReturn(useCallback(() => { if (earlier) void hydrate() }, [earlier, hydrate]))

  // Every page is a chance to see that a bank stopped or works again. Linked
  // banks belong to the personal book only (AGENTS.md).
  const loadReconnect = useReconnectStore((s) => s.load)
  useEffect(() => {
    if (hydrated && effective === SCOPE_PERSONAL && pathname !== RECONNECT_PATH) void loadReconnect()
  }, [hydrated, effective, pathname, loadReconnect])

  // Page hooks read scopeStore.active. Flip it only after the availability
  // check above, before mounting the page, and never write /me/scope here.
  useLayoutEffect(() => {
    if (!hydrated || householdUnavailable) return
    if (active !== effective) syncActive(effective)
  }, [hydrated, householdUnavailable, active, effective, syncActive])

  // Every household page adds up what the members share, which one of them may
  // have changed. This starts before the page reads anything.
  useLayoutEffect(() => {
    if (hydrated && effective === SCOPE_HOUSEHOLD && !householdUnavailable) checkShared()
  }, [hydrated, effective, householdUnavailable, pathname])

  const [createOpen, setCreateOpen] = useState(false)

  const handleSignout = async () => {
    await signout()
    navigate('/signin', { replace: true })
  }

  const handleSwitch = async (next: Scope) => {
    if (next === effective) return
    const view = await setScope(next)
    if (!view || view.active === effective) return
    if (inSettings) syncActive(view.active)
    else navigate(pathForBookSwitch(view.active, pathname), { state: BACK_TO_TAB })
  }

  // Wait for /me/scope before committing to a book or rendering any page so
  // a delayed scope response cannot flash or query the wrong book. A failed
  // first lookup stays on this gate with a manual Retry; nothing loads until
  // the requested book can be verified. What was known on an earlier visit does
  // not turn anyone away from a household they may have joined since.
  if (!hydrated || (earlier && householdUnavailable && !error)) {
    if (error && !loading) {
      return (
        <div className="flex h-dvh w-screen items-center justify-center px-4">
          <div role="alert" className="card max-w-sm p-6 text-center">
            <p className="text-sm font-medium text-ink">Couldn't load your books</p>
            <p className="mt-1 text-xs text-sub">
              We couldn't check which books are available. Try again.
            </p>
            <button
              type="button"
              onClick={() => void hydrate()}
              className="btn btn-primary mt-4"
            >
              Retry
            </button>
          </div>
        </div>
      )
    }
    return (
      <div className="flex h-dvh w-screen items-center justify-center text-soft">
        Loading…
      </div>
    )
  }

  if (householdUnavailable) {
    return <Navigate to={personalPathForHouseholdPath(pathname)} replace />
  }

  // Wait for the account's tab order before showing any navigation, so the
  // default order never flashes before the person's own order arrives.
  if (!accountViews.ready) {
    if (accountViews.status === 'error') {
      return (
        <div className="flex h-dvh w-screen items-center justify-center px-4">
          <div role="alert" className="card max-w-sm p-6 text-center">
            <p className="text-sm font-medium text-ink">Couldn't load your saved settings</p>
            <p className="mt-1 text-xs text-sub">
              We couldn't load your tab order or saved reports. Try again.
            </p>
            <button
              type="button"
              onClick={accountViews.retry}
              className="btn btn-primary mt-4"
            >
              Retry
            </button>
          </div>
        </div>
      )
    }
    return (
      <div className="flex h-dvh w-screen items-center justify-center text-soft">
        Loading…
      </div>
    )
  }

  const pageReady = active === effective
  const household = effective === SCOPE_HOUSEHOLD
  const items = orderNavItems(effective, navOrder)
  const BookIcon = household ? UsersRound : UserRound
  const bookName = household ? 'Household' : 'Personal'
  // The dock holds five. When the book has more pages, the first four follow
  // the person's order and the rest go under More.
  const docked = items.length > PHONE_BAR_COUNT + 1 ? items.slice(0, PHONE_BAR_COUNT) : items
  const more = items.slice(docked.length)

  const books: MenuItem[] = [
    {
      key: 'personal',
      label: <><UserRound size={17} aria-hidden="true" />Personal</>,
      checked: !household,
      onSelect: () => void handleSwitch(SCOPE_PERSONAL),
    },
    available.includes(SCOPE_HOUSEHOLD)
      ? {
          key: 'household',
          label: <><UsersRound size={17} aria-hidden="true" />Household</>,
          checked: household,
          onSelect: () => void handleSwitch(SCOPE_HOUSEHOLD),
        }
      : {
          key: 'create',
          label: <><UserPlus size={17} aria-hidden="true" />Create a household</>,
          onSelect: () => setCreateOpen(true),
        },
  ]
  const account: MenuItem[] = [
    {
      key: 'appearance',
      label: <><Palette size={17} aria-hidden="true" />Appearance</>,
      onSelect: () => navigate('/settings/appearance'),
    },
    {
      key: 'signout',
      label: <><LogOut size={17} aria-hidden="true" />Sign out</>,
      onSelect: () => void handleSignout(),
    },
  ]
  const avatar = (
    <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-full bg-[#f6dfcc] text-xs font-semibold uppercase text-[#774527]">
      {user?.email ? user.email.slice(0, 1) : <UserRound size={16} />}
    </span>
  )

  // Rules belong to Transactions but have an address of their own.
  const place = pathname === '/rules' ? '/transactions' : pathname
  const here = (to: string) => (place === to || place.startsWith(`${to}/`) ? 'page' : undefined)

  // A tab leads back to its page as it was left. The one that is open already
  // leads to its top.
  const toTop = (to: string) => {
    if (pathname !== to) return false
    window.scrollTo({ top: 0, behavior: 'smooth' })
    return true
  }
  const onTab = (to: string) => (e: MouseEvent) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    if (toTop(to)) e.preventDefault()
  }

  const railLink = ({ to, label, icon: Icon }: NavItem) => (
    <Link
      key={to}
      to={to}
      state={BACK_TO_TAB}
      onClick={onTab(to)}
      aria-current={here(to)}
      title={label}
      className="group flex min-h-11 items-center gap-4 rounded-md px-3 font-medium text-rail-ink transition-colors hover:bg-rail-active/60 hover:text-white aria-[current=page]:bg-rail-active aria-[current=page]:text-white max-lg:size-12 max-lg:justify-center max-lg:self-center max-lg:p-0"
    >
      <Icon size={20} aria-hidden="true" className="shrink-0 group-aria-[current=page]:text-[#a99aff]" />
      <span className="max-lg:sr-only">{label}</span>
    </Link>
  )

  return (
    <div className="flex min-h-dvh">
      {/* Computer: icons with names. Tablet: icons only. Phone: the bar below. */}
      <aside className="sticky top-0 hidden h-dvh w-[4.75rem] shrink-0 flex-col self-start bg-rail px-3 pb-4 pt-7 md:flex lg:w-[13.875rem] lg:px-4">
        <Link to={items[0].to} state={BACK_TO_TAB} onClick={onTab(items[0].to)} aria-label="Offbook" className="mb-7 flex items-center gap-3 self-center text-[1.4375rem] font-semibold tracking-[-0.05em] text-white lg:mb-9 lg:self-start lg:px-3">
          <OffbookMark size={34} bare />
          <span className="max-lg:hidden">Offbook</span>
        </Link>
        <div className="mb-6 flex flex-col">
          <Menu
            label="Books"
            triggerLabel={`Switch book · ${bookName}`}
            title={bookName}
            align="start"
            triggerClassName="flex min-h-11 items-center gap-2.5 rounded-md border border-white/15 px-3 font-medium text-white hover:bg-rail-active/60 max-lg:size-12 max-lg:justify-center max-lg:self-center max-lg:p-0"
            trigger={<>
              <BookIcon size={19} aria-hidden="true" className="text-rail-ink" />
              <span className="max-lg:hidden">{bookName}</span>
              <ChevronsUpDown size={15} aria-hidden="true" className="ml-auto text-rail-ink max-lg:hidden" />
            </>}
            items={books}
          />
        </div>
        <nav aria-label="Main" className="flex min-h-0 flex-1 flex-col gap-1.5 overflow-y-auto">
          {items.map((item, i) => (
            <div key={item.to} className={`flex flex-col ${i === items.length - 1 ? 'mt-auto pt-2' : ''}`}>{railLink(item)}</div>
          ))}
        </nav>
        <div className="mt-3 flex flex-col border-t border-white/10 pt-3">
          <Menu
            label="Account"
            triggerLabel="Account menu"
            align="start"
            triggerClassName="flex min-h-12 items-center gap-3 rounded-md px-2 text-left hover:bg-rail-active/60 max-lg:size-12 max-lg:justify-center max-lg:self-center max-lg:p-0"
            trigger={<>
              {avatar}
              <span className="min-w-0 flex-1 truncate text-[0.8125rem] text-rail-ink max-lg:hidden">{user?.email ?? 'Account'}</span>
              <Ellipsis size={16} aria-hidden="true" className="shrink-0 text-rail-ink max-lg:hidden" />
            </>}
            header={user?.email}
            items={account}
          />
        </div>
      </aside>

      {/* The document scrolls vertically. Clip stray horizontal overflow
          without creating another scroll container for sticky elements. */}
      <main className="relative min-w-0 flex-1 overflow-x-clip">
        <div className="flex items-center justify-between px-4 pt-[calc(env(safe-area-inset-top)+0.75rem)] md:hidden">
          <Menu
            label="Books"
            triggerLabel={`Switch book · ${bookName}`}
            align="start"
            triggerClassName="-ml-1 flex min-h-11 items-center gap-2.5 rounded-md px-1 font-medium text-ink"
            trigger={<>
              <span className="grid size-8 place-items-center rounded-[0.625rem] bg-[#16182e]"><OffbookMark size={22} bare /></span>
              {bookName}
              <ChevronDown size={16} aria-hidden="true" className="text-sub" />
            </>}
            items={books}
          />
          <Menu label="Account" triggerLabel="Account menu" triggerClassName="grid size-11 place-items-center" trigger={avatar} header={user?.email} items={account} />
        </div>
        <div className="mx-auto max-w-[87.5rem] px-4 pb-[calc(6rem+env(safe-area-inset-bottom))] pt-2 md:px-6 md:pb-10 md:pt-7 lg:px-8 lg:pt-9 xl:px-11">
          {pageReady || inSettings ? (
            <>
              {/* Keying by book remounts the page on a switch so an open
                  form or late response from the previous book is dropped.
                  Settings stays as it is. */}
              <Outlet key={inSettings ? 'settings' : effective} />
            </>
          ) : (
            <div className="flex min-h-[60vh] items-center justify-center text-soft">Loading…</div>
          )}
        </div>
      </main>

      <nav
        aria-label="Main"
        className="fixed inset-x-0 bottom-0 z-30 flex border-t border-line bg-surface/95 px-1.5 pb-[calc(0.375rem+env(safe-area-inset-bottom))] pt-1.5 backdrop-blur-lg md:hidden"
      >
        {docked.map(({ to, label, icon: Icon }) => (
          <Link key={to} to={to} state={BACK_TO_TAB} onClick={onTab(to)} aria-current={here(to)} className={`${DOCK} font-medium text-sub aria-[current=page]:font-semibold aria-[current=page]:text-accent`}>
            <Icon size={21} aria-hidden="true" />
            {label}
          </Link>
        ))}
        {more.length > 0 && (
          <Menu
            label="More pages"
            triggerLabel="More"
            triggerClassName={`${DOCK} ${more.some((item) => here(item.to)) ? 'font-semibold text-accent' : 'font-medium text-sub'}`}
            trigger={<><Ellipsis size={21} aria-hidden="true" />More</>}
            items={more.map(({ to, label, icon: Icon }) => ({
              key: to,
              label: <><Icon size={18} aria-hidden="true" />{label}</>,
              onSelect: () => { if (!toTop(to)) navigate(to, { state: BACK_TO_TAB }) },
            }))}
          />
        )}
      </nav>
      {createOpen && <HouseholdCreateModal onClose={() => setCreateOpen(false)} />}
      <UpdateAvailableToast />
      <EarlierVisit />
    </div>
  )
}

const DOCK = 'flex min-h-12 min-w-0 flex-1 flex-col items-center justify-center gap-1 rounded-lg text-[clamp(0.55rem,2.65vw,0.65625rem)]'

// EarlierVisit says from when the figures are while those of an earlier visit
// wait for newer ones. It floats, so the page does not move when it goes.
function EarlierVisit() {
  const since = useShownSince()
  if (since == null) return null
  return (
    <div role="status" className="pointer-events-none fixed inset-x-0 bottom-[calc(5rem+env(safe-area-inset-bottom))] z-20 flex justify-center px-4 md:bottom-5">
      <span className="rounded-full border border-line bg-surface px-3.5 py-1.5 text-xs text-sub shadow-float">Updating… Last updated {updatedAt(new Date(since))}</span>
    </div>
  )
}
