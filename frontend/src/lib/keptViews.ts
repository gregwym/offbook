// keptViews remembers how each page was last looked at: its filters and view,
// as the address parameters they are kept in, and the one time and book
// choice shared by the whole app. It holds choices such as "this month", never
// amounts or dates the user did not pick, and lives in this browser for one
// user.
import { currentMonth } from './month'
import { type PeriodChoice, readChoice, writeChoice } from './period'
import { useAuthStore } from '../store/authStore'

const TIME = ['period', 'from', 'to']

type Kept = {
  // What is remembered of the page.
  params: string[]
  // The page reads the shared time choice.
  usesTime?: boolean
  // What a link can ask for besides, for one visit. Such a visit is not
  // remembered.
  asked?: string[]
  // Removes what only stands for the present, such as the current month.
  tidy?: (params: URLSearchParams) => URLSearchParams
}

const PAGES = {
  insights: { params: ['spending', 'changes'], usesTime: true },
  reports: {
    params: [
      'tab', 'chart', 'cashflow_chart', 'spending_chart', 'income_chart', 'style', 'group_by', 'interval',
      'account_id', 'category_id', 'uncategorized', 'merchant', 'tag',
    ],
    usesTime: true,
  },
  investments: { params: ['account', 'by', 'metric'], usesTime: true, asked: ['panel', 'asset'] },
  budgets: {
    params: [],
    usesTime: true,
    asked: ['month'],
    tidy: (params) => {
      const next = new URLSearchParams(params)
      if (!pastMonth(next.get('month'))) next.delete('month')
      return next
    },
  },
  transactions: { params: ['account_id', 'category_id', 'tag', 'search'], usesTime: true, asked: ['transaction'] },
} satisfies Record<string, Kept>

export type KeptPage = keyof typeof PAGES

// pastMonth reads a month before this one.
export const pastMonth = (month: string | null) =>
  month && /^\d{4}-(0[1-9]|1[0-2])$/.test(month) && month < currentMonth() ? month : null

const PREFIX = 'offbook.views.'
// Reports kept its own last view here before the pages shared one.
const OLD_PREFIX = 'offbook.reports.recent.'

// visitToken marks a history entry this tab wrote, so going back to it shows
// the current shared time rather than the time it was written with.
export const visitToken = (user: number | null | undefined) => String(user)

// usesSharedTime says whether a page reads the one time choice.
export const usesSharedTime = (page: KeptPage) => PAGES[page].usesTime === true

// This tab's own copy, so a second tab never changes what this one shows, and
// the views last for the visit where the browser stores nothing.
let views: { user: number; of: Record<string, string> } | null = null

function viewsOf(user: number): Record<string, string> {
  if (views?.user !== user) views = { user, of: stored(user) }
  return views.of
}

function readObject(user: number): Record<string, string> {
  try {
    const raw: unknown = JSON.parse(window.localStorage.getItem(PREFIX + user) ?? '{}')
    if (raw == null || typeof raw !== 'object') return {}
    return Object.fromEntries(Object.entries(raw).filter(([, view]) => typeof view === 'string')) as Record<string, string>
  } catch {
    return {}
  }
}

function writeObject(user: number, of: Record<string, string>) {
  try {
    window.localStorage.setItem(PREFIX + user, JSON.stringify(of))
  } catch {
    // Blocked or full: the views last for this visit.
  }
}

const encodeTime = (choice: PeriodChoice): string => {
  const time = writeChoice(new URLSearchParams(), choice)
  time.set('period', choice.key)
  return time.toString()
}

// migrate turns the pre-shared views of one user into the new shape: the
// personal views carry over, the household ones are dropped, and the shared
// time is the one Insights and Reports used, else This month. Old per-page
// times are discarded.
function migrate(raw: Record<string, string>): Record<string, string> | null {
  const keys = Object.keys(raw)
  if (keys.length === 0) return null
  if (keys.some((key) => !key.includes('/'))) return null
  const oldTime = raw['personal/time'] ?? raw['household/time']
  const out: Record<string, string> = { time: encodeTime(readChoice(new URLSearchParams(oldTime ?? ''))) }
  for (const page of Object.keys(PAGES) as KeptPage[]) {
    const old = raw[`personal/${page}`]
    if (old == null) continue
    const from = new URLSearchParams(old)
    const own = new URLSearchParams()
    for (const name of PAGES[page].params) for (const value of from.getAll(name)) own.append(name, value)
    out[page] = own.toString()
  }
  return out
}

function stored(user: number): Record<string, string> {
  const raw = readObject(user)
  const migrated = migrate(raw)
  if (migrated != null) {
    writeObject(user, migrated)
    return migrated
  }
  // Only the shared keys belong to the current shape.
  const out: Record<string, string> = {}
  for (const key of Object.keys(raw)) {
    if (key === 'time' || (key in PAGES && !key.includes('/'))) out[key] = raw[key]
  }
  return out
}

// sharedChoiceFor is the one time choice every time-bearing page reads.
function sharedChoiceFor(of: Record<string, string>): PeriodChoice {
  return readChoice(new URLSearchParams(of.time ?? ''))
}

export function sharedChoice(user: number | null | undefined): PeriodChoice {
  if (user == null) return { key: 'month' }
  return sharedChoiceFor(viewsOf(user))
}

const sameChoice = (a: PeriodChoice, b: PeriodChoice) =>
  a.key === b.key && (a.key !== 'custom' || ('from' in a && 'from' in b && a.from === b.from && a.to === b.to))

// readTimeLink tells whether an address carries a time of its own, such as a
// link from a chart. Such a time applies to that visit only.
export function hasTimeLink(page: KeptPage, address: URLSearchParams): boolean {
  const kept: Kept = PAGES[page]
  return kept.usesTime === true && TIME.some((name) => address.has(name))
}

function applyShared(view: URLSearchParams, choice: PeriodChoice): URLSearchParams {
  return sameChoice(readChoice(view), choice) ? view : writeChoice(view, choice)
}

// viewFor is how a page opens at an address. A link with conditions of its own
// decides those conditions for one visit. A link whose time is its own keeps
// that time for the visit; one without a time uses the shared choice. An
// address this page already opened (`visited`) keeps its view, except for a
// time that was changed since. Any other one opens as the page was left, with
// the shared time.
export function viewFor(
  user: number,
  page: KeptPage,
  address: URLSearchParams,
  state: boolean | { visited?: boolean; link?: boolean } = false,
): URLSearchParams {
  const visited = typeof state === 'boolean' ? state : state.visited === true
  const locked = typeof state === 'boolean' ? false : state.link === true
  const { params, usesTime = false, asked = [], tidy }: Kept = PAGES[page]
  const of = viewsOf(user)
  const shared = sharedChoiceFor(of)
  const done = (view: URLSearchParams) => (tidy ? tidy(view) : view)
  if (locked) return done(address)
  const timeLink = hasTimeLink(page, address)
  if (!visited) {
    const ownLink = [...params, ...asked, ...(usesTime ? TIME : [])].some((name) => address.has(name))
    if (ownLink) {
      // A link decides the page's other conditions; it still uses the shared
      // time unless it brought a time of its own.
      const view = done(address)
      return timeLink || !usesTime ? view : applyShared(view, shared)
    }
    let view = address
    const last = of[page]
    if (last) {
      view = new URLSearchParams(address)
      for (const [name, value] of new URLSearchParams(last)) view.append(name, value)
    }
    return usesTime ? applyShared(view, shared) : view
  }
  return usesTime ? applyShared(done(address), shared) : done(address)
}

// keepView remembers what the page shows now. Time is kept separately, only
// when the user changes it, so a link's own time is never written back.
export function keepView(user: number, page: KeptPage, view: URLSearchParams) {
  const { params, asked = [] }: Kept = PAGES[page]
  if (asked.some((name) => view.has(name))) return
  const kept = viewsOf(user)
  const before = JSON.stringify(kept)
  const own = new URLSearchParams()
  for (const name of params) for (const value of view.getAll(name)) own.append(name, value)
  kept[page] = own.toString()
  if (JSON.stringify(kept) === before) return
  writeObject(user, kept)
}

// forgetAccountFilters drops the account filters of Investments, Reports and
// Transactions when the book changes. They belong to the book being left and
// must not be restored on the other side; the rest of each page's view stays.
export function forgetAccountFilters(user: number | null | undefined) {
  if (user == null) return
  const kept = viewsOf(user)
  const before = JSON.stringify(kept)
  for (const [page, name] of [['investments', 'account'], ['reports', 'account_id'], ['transactions', 'account_id']] as const) {
    const view = kept[page]
    if (view == null) continue
    const next = new URLSearchParams(view)
    if (!next.has(name)) continue
    next.delete(name)
    kept[page] = next.toString()
  }
  if (JSON.stringify(kept) !== before) writeObject(user, kept)
}

// keepSharedTime remembers the one time every page reads.
export function keepSharedTime(user: number, choice: PeriodChoice) {
  const kept = viewsOf(user)
  const next = encodeTime(choice)
  if (kept.time === next) return
  kept.time = next
  writeObject(user, kept)
}

// forgetViews is for a sign-out: the next person at this browser finds none.
export function forgetViews() {
  views = null
  try {
    for (const key of Object.keys(window.localStorage)) {
      if (key.startsWith(PREFIX) || key.startsWith(OLD_PREFIX)) window.localStorage.removeItem(key)
    }
  } catch {
    // Nothing was stored where storage is blocked.
  }
}

useAuthStore.subscribe((now, before) => { if (before.user && now.user?.id !== before.user.id) forgetViews() })
