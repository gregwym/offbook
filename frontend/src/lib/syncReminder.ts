// Whether to ask for a new sign-in a connection needs (#1174). The screens
// share this; the backend's notice follows the same rule (reauthReminderDue).
import type { Account } from '../types/account'
import type { PlaidItem } from '../types/plaid'
import { consentOf } from './plaidConsent'

const DAY_MS = 24 * 60 * 60 * 1000

export type SyncPreferences = {
  sync_paused?: boolean
  // Whole days after the last complete sync before the reminder. 0: at once.
  reauth_reminder_days?: number
  // When every applicable kind of data last synced in full.
  last_complete_sync_at?: string | null
}

// The bank no longer lets Offbook in until the owner signs in again.
export function needsSignIn(it: PlaidItem): boolean {
  return it.last_sync_status === 'reauth_required' || consentOf(it)?.state === 'expired'
}

// reminderAfter is the moment the delay runs out. Null when there is none to
// wait for: no delay, or nothing has synced in full yet.
export function reminderAfter(c: SyncPreferences): number | null {
  if (!c.reauth_reminder_days || !c.last_complete_sync_at) return null
  return Date.parse(c.last_complete_sync_at) + c.reauth_reminder_days * DAY_MS
}

// reminderHeld says why a needed sign-in is not asked for now. Null: ask.
export function reminderHeld(c: SyncPreferences, now = Date.now()): 'paused' | 'delayed' | null {
  if (c.sync_paused) return 'paused'
  const after = reminderAfter(c)
  return after !== null && now <= after ? 'delayed' : null
}

// syncQuiet says whether an account whose data is not coming in should read
// calmly: its connection is paused or its sign-in reminder is put off. Another
// failure keeps its warning.
export function syncQuiet(a: Account, now = Date.now()): boolean {
  if (a.last_sync_status === 'reauth_required') return reminderHeld(a, now) !== null
  return !!a.sync_paused && (a.last_sync_status === 'ok' || a.last_sync_status === 'never')
}
