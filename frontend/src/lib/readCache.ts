// readCache keeps the last answer to every request a page is built from, so a
// page that was open before shows at once and is then brought up to date in
// place. Answers belong to one user and one book:
//   - another user, or a sign-out, empties it, and an answer still on its way
//     for the last user is dropped;
//   - the household's answers also go when what is shared with the reader
//     changed, or when the server no longer lets them read one.
import { isAxiosError } from 'axios'
import { setWrittenHandler } from '../api/client'
import { getAccountBalances } from '../api/dashboard'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'
import type { AccountBalance } from '../types/dashboard'
import { SCOPE_HOUSEHOLD } from '../types/scope'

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
}

const NOTHING: Answer<never> = { data: undefined, at: null, loading: false, error: null, current: false }

// outdated is an answer from before a change made here, until the next one is
// in. A page dims its figures that long, or says that it is updating, so they
// are not taken for the new ones.
export const outdated = ({ data, loading, current }: Answer<unknown>) => data !== undefined && loading && !current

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

// The order in which reads and changes were made.
let clock = 0
let written = 0

function slotOf(key: string): Slot {
  let slot = slots.get(key)
  if (!slot) slots.set(key, slot = { key, answer: NOTHING, asked: 0, flight: null, read: null, watchers: new Set() })
  return slot
}

function set(slot: Slot, answer: Answer<unknown>) {
  slot.answer = answer
  for (const watcher of slot.watchers) watcher()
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
      set(slot, { data, at: Date.now(), loading: false, error: null, current: asked > written })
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
  set(slot, { ...slot.answer, data, at: Date.now(), error: null, current: true })
}

// watch keeps a request up to date while a page shows it.
export function watch(key: string, watcher: () => void): () => void {
  const slot = slotOf(key)
  slot.watchers.add(watcher)
  return () => { slot.watchers.delete(watcher) }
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
export function sharedAccounts() {
  const before = answerTo<AccountBalance[]>(SHARED).data
  const from = clock
  return refresh(SHARED, async () => {
    const now = await getAccountBalances(SCOPE_HOUSEHOLD)
    if (!before || sharing(before) !== sharing(now)) {
      forget((slot) => slot.key.startsWith(`${SCOPE_HOUSEHOLD}/`) && slot.key !== SHARED && slot.asked <= from)
    }
    return now
  })
}

// checkShared runs as a household page opens, before the page reads anything.
export const checkShared = () => void sharedAccounts().catch(() => { /* the earlier list still stands */ })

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
  for (const slot of slots.values()) {
    slot.flight = null
    set(slot, NOTHING)
    if (slot.watchers.size === 0) slots.delete(slot.key)
  }
}

useAuthStore.subscribe((now, before) => { if (now.user?.id !== before.user?.id) emptyReadCache() })
useScopeStore.subscribe((now, before) => {
  if (now.householdId !== before.householdId) forget((slot) => slot.key.startsWith(`${SCOPE_HOUSEHOLD}/`))
})
