import type { PlaidItem } from '../types/plaid'
import { localDay } from './today'

// Two weeks, so that someone who opens Offbook once a week sees it twice.
const SOON_MS = 14 * 24 * 60 * 60 * 1000

export type Consent = { state: 'later' | 'soon' | 'expired'; day: string }

// consentOf says when the owner has to authorize a bank again (#875). Null
// when the bank gave no date, or nothing depends on this connection any more.
export function consentOf(
  it: Pick<PlaidItem, 'consent_expires_at' | 'replaced'> & { last_sync_status: string | null },
  now = Date.now(),
): Consent | null {
  if (!it.consent_expires_at || it.replaced || it.last_sync_status === 'disconnected') return null
  const left = new Date(it.consent_expires_at).getTime() - now
  return { state: left <= 0 ? 'expired' : left <= SOON_MS ? 'soon' : 'later', day: localDay(it.consent_expires_at) }
}
