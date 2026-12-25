import type { Account, SyncStatus } from '../types/account'

// Once a Plaid-linked account's last known-good sync is older than this, we
// flag it stale even if last_sync_status still reads "ok"/"ok_with_errors" —
// the hourly scheduler (#905) should have refreshed it well before now, so
// silence this long means the schedule isn't reaching this item (crashed
// scheduler, host down, etc.), not that Plaid itself is failing (#365).
const STALE_AFTER_MS = 3 * 24 * 60 * 60 * 1000

export function isStale(status: SyncStatus, lastSyncedAt: string | null, nowMs: number): boolean {
  if (status !== 'ok' && status !== 'ok_with_errors') return false
  if (!lastSyncedAt) return false
  const t = Date.parse(lastSyncedAt)
  if (Number.isNaN(t)) return false
  return nowMs - t > STALE_AFTER_MS
}

// needsNotice says whether an account's row has more to say than its name and
// balance. A phone shows the connection only then.
export function needsNotice(a: Account, nowMs = Date.now()): boolean {
  if (!a.is_active || a.needs_attention) return true
  return a.last_sync_status !== null && (a.last_sync_status !== 'ok' || isStale(a.last_sync_status, a.last_synced_at, nowMs))
}
