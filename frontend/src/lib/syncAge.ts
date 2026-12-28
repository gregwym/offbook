import type { Account, SyncStatus } from '../types/account'
import { needsSignIn } from './syncReminder'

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

// syncNeedsNotice says whether a linked account's connection is not simply working.
export function syncNeedsNotice(a: Account, nowMs = Date.now()): boolean {
  return a.last_sync_status !== null && (!!a.sync_paused || a.last_sync_status !== 'ok' || isStale(a.last_sync_status, a.last_synced_at, nowMs) || needsSignIn(a, nowMs))
}

// needsNotice says whether an account's row has more to say than its name,
// balance and change.
export function needsNotice(a: Account): boolean {
  return a.needs_attention || syncNeedsNotice(a)
}
