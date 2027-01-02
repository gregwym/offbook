import { refreshPrices, type PriceRefreshResult } from '../../api/prices'
import { errMsg } from '../../lib/errors'
import { useAuthStore } from '../../store/authStore'

type RefreshView = { busy: boolean; note: string | null; error: string | null }

const IDLE: RefreshView = { busy: false, note: null, error: null }

// The refresh outlives the settings section, so leaving Settings while it
// runs and coming back finds the same run instead of starting another one.
let view = IDLE
let inFlight: Promise<void> | null = null
let generation = 0
const watchers = new Set<() => void>()

export const currentRefresh = () => view

function publish(next: RefreshView) {
  view = next
  for (const watcher of watchers) watcher()
}

export function subscribeRefresh(watcher: () => void) {
  watchers.add(watcher)
  return () => { watchers.delete(watcher) }
}

function clearRefresh() {
  generation++
  inFlight = null
  if (view !== IDLE) publish(IDLE)
}

// A result belongs to the person who asked for it. Signing out or handing the
// tab to someone else drops it, and a late answer from the old request is
// ignored instead of publishing it to the next person.
useAuthStore.subscribe((now, before) => {
  if (now.user?.id !== before.user?.id) clearRefresh()
})

// resetPriceRefresh clears the remembered result between tests.
export function resetPriceRefresh() {
  clearRefresh()
}

export function dismissRefresh() {
  publish({ ...view, note: null })
}

// refreshSummary says how many prices were updated, which were skipped and how
// many daily closes were added; missing days stay visible so the user can retry.
function refreshSummary(r: PriceRefreshResult): string {
  const parts = [`${r.refreshed} price${r.refreshed === 1 ? '' : 's'} refreshed`]
  if (r.skipped.length > 0) parts.push(`not updated: ${r.skipped.join(', ')}`)
  if (r.historical > 0) parts.push(`${r.historical} historical prices added`)
  if (r.history_incomplete) parts.push('Some days are missing. Refresh again to retry.')
  return parts.join(' · ')
}

// refreshPricesNow sends only one request at a time: clicking again while it
// runs, or coming back to the section, joins the run already on its way.
export function refreshPricesNow(): Promise<void> {
  if (inFlight) return inFlight
  const run = generation
  publish({ busy: true, note: null, error: null })
  const done = refreshPrices().then(
    (result) => {
      if (run === generation) publish({ busy: false, note: refreshSummary(result), error: null })
    },
    (err: unknown) => {
      if (run === generation) publish({ busy: false, note: null, error: errMsg(err) })
    },
  ).finally(() => { if (run === generation) inFlight = null })
  inFlight = done
  return done
}
