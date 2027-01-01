// deviceCopy keeps what one user saw last on this device, so Offbook opens with
// it after a reload or without a connection. Everything in it belongs to the
// user named in it: a sign-out or another user empties it, and a tab that still
// belongs to someone else can no longer write to it.
import { changeRows, readRows } from './deviceDatabase'
import { loadedEntryScripts } from './versionCheck'

const OWNER = 'owner'
type Owner = { user: number; version: string; session: unknown }

// What is kept can look different in every version, so each starts anew.
const version = () => loadedEntryScripts().join()
const ownerOf = (row: unknown) => row as Owner | undefined

export type Rows = Map<string, unknown>

// Whose copy this tab writes; null while nobody is signed in.
let owner: number | null = null
const waiting: Rows = new Map()
let timer: ReturnType<typeof setTimeout> | undefined

// readCopy is the last session and everything kept of it.
export async function readCopy<T>(): Promise<{ session: T; rows: Rows } | null> {
  const rows = await readRows()
  const last = ownerOf(rows.get(OWNER))
  rows.delete(OWNER)
  return last?.version === version() ? { session: last.session as T, rows } : null
}

// claimCopy makes the copy this user's. What another user or version left goes.
export function claimCopy(user: number, session: unknown): Promise<void> {
  owner = user
  return changeRows(OWNER, (row) => ({
    clear: ownerOf(row)?.user !== user || ownerOf(row)?.version !== version(),
    rows: [[OWNER, { user, version: version(), session } satisfies Owner]],
  }))
}

// emptyCopy is for a sign-out.
export function emptyCopy(): Promise<void> {
  owner = null
  waiting.clear()
  clearTimeout(timer)
  return changeRows(OWNER, () => ({ clear: true }))
}

// keep notes the last value under a name; null removes it. Values that change
// together are written together.
export function keep(name: string, value: unknown) {
  if (owner == null) return
  waiting.set(name, value)
  clearTimeout(timer)
  timer = setTimeout(() => void writeWaiting(), 300)
}

async function writeWaiting() {
  clearTimeout(timer)
  if (waiting.size === 0) return
  const user = owner
  const rows = [...waiting]
  waiting.clear()
  await changeRows(OWNER, (row) => (ownerOf(row)?.user === user ? { rows } : {}))
}

// A phone can end a page in the background without another word.
document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden') void writeWaiting() })
window.addEventListener('pagehide', () => void writeWaiting())

// Who takes back what it kept, once the same user is known to be here.
const takers = new Set<(rows: Rows) => void>()
export const onRestore = (take: (rows: Rows) => void) => { takers.add(take) }
export const restore = (rows: Rows) => { for (const take of takers) take(rows) }

type Store<S> = { setState: (part: Partial<S>) => void; subscribe: (listener: (now: S, before: S) => void) => unknown }

// keepStore keeps a store that every page needs. `kept` is the part worth
// keeping, or null while there is nothing to keep yet.
export function keepStore<S>(name: string, store: Store<S>, kept: (state: S) => Partial<S> | null) {
  const key = `store:${name}`
  store.subscribe((now, before) => {
    const part = kept(now)
    if (part && JSON.stringify(part) !== JSON.stringify(kept(before))) keep(key, part)
  })
  onRestore((rows) => {
    const part = rows.get(key) as Partial<S> | undefined
    if (part) store.setState(part)
  })
}
