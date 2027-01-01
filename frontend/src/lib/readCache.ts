// readCache keeps the last answer to every request a page is built from, so a
// page that was open before shows at once and is then brought up to date in
// place. Answers belong to one user and one book:
//   - another user, or a sign-out, empties it, and an answer still on its way
//     for the last user is dropped;
//   - the household's answers also go when what is shared with the reader
//     changed, or when the server no longer lets them read one.
// This device keeps a copy of them (deviceCopy.ts) for the next time Offbook
// opens.
import { isAxiosError } from 'axios'
import { setWrittenHandler } from '../api/client'
import { getAccountBalances } from '../api/dashboard'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'
import type { AccountBalance } from '../types/dashboard'
import { SCOPE_HOUSEHOLD } from '../types/scope'
import { keep, onRestore } from './deviceCopy'

export type Answer<T> = {
  // The last answer, also while a newer one is on its way or failed to come.
  data: T | undefined
  // When it was read.
  at: number | null
  loading: boolean
  // Why the last read failed; null once one succeeds.
  error: unknown
  // Nothing was changed from this device since the answer was asked for.
  current: boolean
  // From an earlier visit, and not read again yet.
  earlier: boolean
}

const NOTHING: Answer<never> = { data: undefined, at: null, loading: false, error: null, current: false, earlier: false }

// outdated is an answer from before a change made here, until the next one is
// in. A page dims its figures that long, or says that it is updating, so they
// are not taken for the new ones.
export const outdated = ({ data, loading, current }: Answer<unknown>) => data !== undefined && loading && !current

// unchanged is an answer that may stand for the new one until that is in: of
// this visit and from after the last change, or of an earlier visit, which the
// page labels, as long as nothing was changed since Offbook opened.
export const unchanged = ({ data, current, earlier }: Answer<unknown>) => data !== undefined && (current || (earlier && written === 0))

type Slot = {
  key: string
  answer: Answer<unknown>
  // When the answer was asked for, on the clock below.
  asked: number
  flight: { asked: number; done: Promise<void> } | null
  // How a page on screen reads it, and who is told.
  read: (() => Promise<unknown>) | null
  watchers: Set<() => void>
}

const slots = new Map<string, Slot>()
// Who follows every slot.
const onlookers = new Set<() => void>()

// What this device kept of an earlier visit.
type KeptAnswer = Pick<Answer<unknown>, 'data' | 'at' | 'current'>
const KEPT = 'answer:'
const WRITTEN = 'written'
const MOST_KEPT = 300
const LONGEST_KEPT = 30 * 24 * 60 * 60 * 1000

// Household answers of an earlier visit wait here until it is known that the
// same accounts are still shared. Without a connection nobody can tell, and the
// reader sees what they saw before.
const held = new Map<string, Answer<unknown>>()

// The order in which reads and changes were made.
let clock = 0
let written = 0

function slotOf(key: string): Slot {
  let slot = slots.get(key)
  if (!slot) slots.set(key, slot = { key, answer: NOTHING, asked: 0, flight: null, read: null, watchers: new Set() })
  return slot
}

function show(slot: Slot, answer: Answer<unknown>) {
  slot.answer = answer
  for (const watcher of [...slot.watchers, ...onlookers]) watcher()
}

function set(slot: Slot, answer: Answer<unknown>) {
  const { data, at, current } = answer
  if (data !== slot.answer.data) keep(KEPT + slot.key, data === undefined ? null : { data, at, current } satisfies KeptAnswer)
  show(slot, answer)
}

// ask reads a request again. A read already on its way serves everyone who
// asks, unless something was changed after it began.
function ask(slot: Slot, read: () => Promise<unknown>): Promise<void> {
  if (slot.flight && slot.flight.asked > written) return slot.flight.done
  const asked = ++clock
  const last = () => slot.flight?.asked === asked
  // Who waits for a read that another one replaced waits for that one.
  const done: Promise<void> = read().then(
    (data) => {
      if (!last()) return slot.flight?.done
      slot.flight = null
      slot.asked = asked
      set(slot, { ...NOTHING, data, at: Date.now(), current: asked > written })
    },
    (error: unknown) => {
      if (!last()) return slot.flight?.done
      slot.flight = null
      set(slot, refused(error) ? { ...NOTHING, error } : { ...slot.answer, loading: false, error })
    },
  )
  slot.flight = { asked, done }
  set(slot, { ...slot.answer, loading: true })
  return done
}

// The reader may no longer see it, or it is gone. Any other failure says
// nothing about the last answer.
const refused = (error: unknown) => isAxiosError(error) && (error.response?.status === 403 || error.response?.status === 404)

// answerTo is the last answer to a request.
export const answerTo = <T,>(key: string) => slotOf(key).answer as Answer<T>

// refresh reads a request for code outside a component, and fails as it does.
export async function refresh<T>(key: string, read: () => Promise<T>): Promise<T> {
  const slot = slotOf(key)
  await ask(slot, read)
  const { data, at, error } = slot.answer
  if (at == null || error != null) throw error ?? new Error('Signed out')
  return data as T
}

// answered puts what a save sent back in the place of the last answer.
export function answered<T>(key: string, data: T) {
  const slot = slotOf(key)
  slot.asked = ++clock
  set(slot, { ...slot.answer, data, at: Date.now(), error: null, current: true, earlier: false })
}

// watch keeps a request up to date while a page shows it.
export function watch(key: string, watcher: () => void): () => void {
  const slot = slotOf(key)
  const turn = (act: () => void) => {
    act()
    if (slot.answer.earlier) for (const onlooker of onlookers) onlooker()
  }
  turn(() => slot.watchers.add(watcher))
  return () => turn(() => slot.watchers.delete(watcher))
}

export function open(key: string, read: () => Promise<unknown>): Promise<void> {
  const slot = slotOf(key)
  slot.read = read
  return ask(slot, read)
}

const shown = () => [...slots.values()].filter((slot) => slot.watchers.size > 0 && slot.read)

// What a page shows is never older than the last change made here, also when
// the change was still being saved as the page opened.
setWrittenHandler(() => {
  written = ++clock
  keep(WRITTEN, Date.now())
  for (const slot of slots.values()) slot.answer = { ...slot.answer, current: false }
  for (const slot of shown()) void ask(slot, slot.read!)
})

// Lists with a store of their own load again along with the page.
const reloads = new Set<() => void>()
export function onReturn(reload: () => void): () => void {
  reloads.add(reload)
  return () => { reloads.delete(reload) }
}

// Back to this tab or window, the page catches up with other devices. Leaving
// and coming back fire several events; only the first one back counts.
let away = false
const leave = () => { away = true }
const back = () => {
  if (!away || document.visibilityState === 'hidden') return
  away = false
  if (useAuthStore.getState().user == null) return
  if (useScopeStore.getState().active === SCOPE_HOUSEHOLD) checkShared()
  for (const slot of shown()) void ask(slot, slot.read!)
  for (const reload of reloads) reload()
}
window.addEventListener('blur', leave)
window.addEventListener('focus', back)
document.addEventListener('visibilitychange', () => (document.visibilityState === 'hidden' ? leave() : back()))

const SHARED = `${SCOPE_HOUSEHOLD}/accounts`

// sharedAccounts lists the accounts the household shares with the reader. The
// household's figures add those up, so once that list or what may be seen of an
// account changed, none of the earlier answers may show again.
export async function sharedAccounts() {
  const before = answerTo<AccountBalance[]>(SHARED).data ?? (held.get(SHARED)?.data as AccountBalance[] | undefined)
  const from = clock
  try {
    const list = await refresh(SHARED, async () => {
      const now = await getAccountBalances(SCOPE_HOUSEHOLD)
      if (!before || sharing(before) !== sharing(now)) {
        dropHeld()
        forget((slot) => slot.key.startsWith(`${SCOPE_HOUSEHOLD}/`) && slot.key !== SHARED && slot.asked <= from)
      }
      return now
    })
    releaseHeld()
    return list
  } catch (error) {
    if (unreachable(error)) releaseHeld()
    else dropHeld()
    throw error
  }
}

// checkShared runs as a household page opens, before the page reads anything.
export const checkShared = () => void sharedAccounts().catch(() => { /* the earlier list still stands */ })

const unreachable = (error: unknown) => isAxiosError(error) && (!error.response || error.response.status >= 500)

const sharing = (rows: AccountBalance[]) =>
  rows.map((row) => `${row.account_id}:${row.visibility}`).sort().join()

// forget drops answers. What is on screen is read again.
function forget(which: (slot: Slot) => boolean) {
  for (const slot of [...slots.values()].filter(which)) {
    set(slot, { ...NOTHING, loading: slot.flight != null })
    if (slot.watchers.size > 0 && slot.read) void ask(slot, slot.read)
  }
}

// emptyReadCache is for a change of user: nothing of theirs stays, and nothing
// still on its way arrives.
export function emptyReadCache() {
  held.clear()
  for (const slot of slots.values()) {
    slot.flight = null
    set(slot, NOTHING)
    if (slot.watchers.size === 0) slots.delete(slot.key)
  }
}

useAuthStore.subscribe((now, before) => { if (now.user?.id !== before.user?.id) emptyReadCache() })
useScopeStore.subscribe((now, before) => {
  if (now.householdId === before.householdId) return
  if (before.householdId != null) dropHeld()
  forget((slot) => slot.key.startsWith(`${SCOPE_HOUSEHOLD}/`))
})

onRestore((rows) => {
  const changed = (rows.get(WRITTEN) as number | undefined) ?? 0
  const answers = [...rows].filter(([name]) => name.startsWith(KEPT)).map(([name, row]) => ({ name, ...(row as KeptAnswer) }))
  answers.sort((a, b) => b.at! - a.at!)
  for (const [i, { name, data, at, current }] of answers.entries()) {
    if (i >= MOST_KEPT || Date.now() - at! > LONGEST_KEPT) {
      keep(name, null)
      continue
    }
    const key = name.slice(KEPT.length)
    const answer = { ...NOTHING, data, at, current: current && at! > changed, earlier: true }
    if (key.startsWith(`${SCOPE_HOUSEHOLD}/`)) held.set(key, answer)
    else showEarlier(key, answer)
  }
})

function showEarlier(key: string, answer: Answer<unknown>) {
  const slot = slotOf(key)
  const { data, loading, error } = slot.answer
  if (data === undefined) show(slot, { ...answer, loading, error })
}

function releaseHeld() {
  const answers = [...held]
  held.clear()
  for (const [key, answer] of answers) showEarlier(key, answer)
}

function dropHeld() {
  for (const key of held.keys()) keep(KEPT + key, null)
  held.clear()
}

// shownSince is the time of the oldest answer on screen that is from an earlier
// visit and still waits for a newer one; null when there is none.
export function shownSince(): number | null {
  let since: number | null = null
  for (const { answer, watchers } of slots.values()) {
    if (watchers.size > 0 && answer.earlier && answer.error == null) since = Math.min(since ?? Infinity, answer.at!)
  }
  return since
}

export function watchAll(onlooker: () => void): () => void {
  onlookers.add(onlooker)
  return () => { onlookers.delete(onlooker) }
}
