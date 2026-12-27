import { reminderAfter, type SyncPreferences } from '../lib/syncReminder'
import { localDay } from '../lib/today'
import { DateDisplay } from './DateDisplay'
import { TimeAgo } from './TimeAgo'

// The latest moment a Date can hold. A very long delay ends after it.
const LAST_DATE_MS = 8.64e15

// LastSuccess says how old a paused or put-off connection's data is, and for a
// delayed one when the sign-in will be asked for (#1174).
export function LastSuccess({ connection, delayed, now }: { connection: SyncPreferences; delayed?: boolean; now?: () => number }) {
  const after = delayed ? reminderAfter(connection) : null
  return (
    <>
      {connection.last_complete_sync_at
        ? <>Last successful sync <TimeAgo when={connection.last_complete_sync_at} now={now} /></>
        : 'No successful sync yet'}
      {after !== null && (after <= LAST_DATE_MS
        ? <> · Reminder after <DateDisplay value={localDay(new Date(after))} /></>
        : ` · Reminder after ${connection.reauth_reminder_days} days`)}
    </>
  )
}
