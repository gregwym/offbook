// keptViews remembers how each page was last looked at: its time, filters and
// view, as the address parameters they are kept in. It holds choices such as
// "this month", never amounts or dates the user did not pick, and lives in this
// browser for one user, with the personal and household books apart.
import { currentMonth } from './month'
import { readChoice, writeChoice } from './period'
import { useAuthStore } from '../store/authStore'
import type { Scope } from '../types/scope'

const TIME = ['period', 'from', 'to']

type Kept = {
  // What is remembered of the page.
  params: string[]
  // Insights and Reports look at the same time.
  sharesTime?: boolean
  // What a link can ask for besides, for one visit. Such a visit is not
  // remembered.
  asked?: string[]
  // Removes what only stands for the present, such as the current month.
  tidy?: (params: URLSearchParams) => URLSearchParams
}

const PAGES = {
  insights: { params: ['spending', 'changes'], sharesTime: true },
  reports: {
    params: [
      'tab', 'chart', 'cashflow_chart', 'spending_chart', 'income_chart', 'style', 'group_by', 'interval',
      'account_id', 'category_id', 'uncategorized', 'merchant', 'tag',
    ],
    sharesTime: true,
  },
  investments: { params: [...TIME, 'account', 'by', 'metric'], asked: ['panel', 'asset'] },
  budgets: {
    params: ['month'],
    tidy: (params) => {
      const next = new URLSearchParams(params)
      if (!pastMonth(next.get('month'))) next.delete('month')
      return next
    },
  },
  transactions: { params: [...TIME, 'account_id', 'category_id', 'tag', 'search'], asked: ['transaction'] },
} satisfies Record<string, Kept>

export type KeptPage = keyof typeof PAGES

// pastMonth reads a month before this one.
export const pastMonth = (month: string | null) =>
  month && /^\d{4}-(0[1-9]|1[0-2])$/.test(month) && month < currentMonth() ? month : null

const PREFIX = 'offbook.views.'
// Reports kept its own last view here before the pages shared one.
const OLD_PREFIX = 'offbook.reports.recent.'

// This tab's own copy, so a second tab never changes what this one shows, and
// the views last for the visit where the browser stores nothing.
let views: { user: number; of: Record<string, string> } | null = null

function viewsOf(user: number): Record<string, string> {
  if (views?.user !== user) views = { user, of: stored(user) }
  return views.of
}

function stored(user: number): Record<string, string> {
  try {
    const read: unknown = JSON.parse(window.localStorage.getItem(PREFIX + user) ?? '{}')
    if (read == null || typeof read !== 'object') return {}
    return Object.fromEntries(Object.entries(read).filter(([, view]) => typeof view === 'string'))
  } catch {
    return {}
  }
}

const same = (a: URLSearchParams, b: URLSearchParams) =>
  JSON.stringify(readChoice(a)) === JSON.stringify(readChoice(b))

// viewFor is how a page opens at an address. A link with conditions of its own
// decides everything. An address this page already opened (`visited`) keeps its
// view, except for a time that was changed on the other page since. Any other
// one opens as the page was left.
export function viewFor(user: number, scope: Scope, page: KeptPage, address: URLSearchParams, visited: boolean): URLSearchParams {
  const { params, sharesTime, asked = [], tidy }: Kept = PAGES[page]
  const views = viewsOf(user)
  const time = sharesTime ? views[`${scope}/time`] : undefined
  const names = sharesTime ? [...params, ...TIME] : params
  if (!visited && [...names, ...asked].some((name) => address.has(name))) return tidy ? tidy(address) : address
  let view = address
  const last = views[`${scope}/${page}`]
  if (!visited && last) {
    view = new URLSearchParams(address)
    for (const [name, value] of new URLSearchParams(last)) view.append(name, value)
  }
  if (time) {
    const kept = new URLSearchParams(time)
    if (!same(view, kept)) view = writeChoice(view, readChoice(kept))
  }
  return tidy ? tidy(view) : view
}

// keepView remembers what the page shows now.
export function keepView(user: number, scope: Scope, page: KeptPage, view: URLSearchParams) {
  const { params, sharesTime, asked = [] }: Kept = PAGES[page]
  if (asked.some((name) => view.has(name))) return
  const kept = viewsOf(user)
  const before = JSON.stringify(kept)
  const own = new URLSearchParams()
  for (const name of params) for (const value of view.getAll(name)) own.append(name, value)
  kept[`${scope}/${page}`] = own.toString()
  if (sharesTime) {
    const choice = readChoice(view)
    const time = writeChoice(new URLSearchParams(), choice)
    time.set('period', choice.key)
    kept[`${scope}/time`] = time.toString()
  }
  if (JSON.stringify(kept) === before) return
  try {
    window.localStorage.setItem(PREFIX + user, JSON.stringify(kept))
  } catch {
    // Blocked or full: the views last for this visit.
  }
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
