// Whether to ask for a new sign-in a connection needs (#1174). The screens
// share this; the backend's notice follows the same rule (reauthReminderDue).
import { consentOf } from './plaidConsent'

const DAY_MS = 24 * 60 * 60 * 1000

export type SyncPreferences = {
  sync_paused?: boolean
  // Whole days after the last complete sync before the reminder. 0: at once.
  reauth_reminder_days?: number
  // When every applicable kind of data last synced in full.
  last_complete_sync_at?: string | null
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

// What both a connection and an account it feeds say about it.
export type SyncState = SyncPreferences & {
  last_sync_status: string | null
  // When the bank ends Offbook's access. Most banks give no date.
  consent_expires_at?: string | null
  replaced?: boolean
}

// The bank no longer lets Offbook in until the owner signs in again. Access
// can run out before a sync comes back saying so.
export function needsSignIn(c: SyncState, now = Date.now()): boolean {
  return c.last_sync_status === 'reauth_required' || consentOf(c, now)?.state === 'expired'
}

// syncHold says why a connection is not asking for a sign-in it needs, or why
// it is not updating on its own. Null: nothing holds it back.
export function syncHold(c: SyncState, now = Date.now()): 'paused' | 'delayed' | null {
  if (c.last_sync_status === null || c.last_sync_status === 'disconnected') return null
  if (needsSignIn(c, now)) return reminderHeld(c, now)
  return c.sync_paused ? 'paused' : null
}

// Another failure keeps its own words and warning. These say nothing else.
const speaksOfSignInOnly = (c: SyncState) => ['ok', 'never', 'reauth_required'].includes(c.last_sync_status ?? '')

// syncQuiet says whether to read Paused or Not updating, calmly.
export function syncQuiet(c: SyncState, now = Date.now()): boolean {
  return speaksOfSignInOnly(c) && syncHold(c, now) !== null
}

// signInDue says whether to read as a bank that waits for a new sign-in.
export function signInDue(c: SyncState, now = Date.now()): boolean {
  return speaksOfSignInOnly(c) && needsSignIn(c, now) && !reminderHeld(c, now)
}
