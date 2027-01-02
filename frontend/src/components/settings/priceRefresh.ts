import { refreshPrices, type PriceRefreshResult } from '../../api/prices'
import { errMsg } from '../../lib/errors'

type RefreshView = { busy: boolean; note: string | null; error: string | null }

const IDLE: RefreshView = { busy: false, note: null, error: null }

// The refresh outlives the settings section, so leaving Settings while it
// runs and coming back finds the same run instead of starting another one.
let view = IDLE
let inFlight: Promise<void> | null = null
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

// resetPriceRefresh clears the remembered result between tests.
export function resetPriceRefresh() {
  view = IDLE
  inFlight = null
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
  publish({ busy: true, note: null, error: null })
  const done = refreshPrices().then(
    (result) => { publish({ busy: false, note: refreshSummary(result), error: null }) },
    (err: unknown) => { publish({ busy: false, note: null, error: errMsg(err) }) },
  ).finally(() => { inFlight = null })
  inFlight = done
  return done
}
