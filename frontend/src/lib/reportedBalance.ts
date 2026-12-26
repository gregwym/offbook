// How the Accounts row describes the latest balance report (#673). A report
// of today's balance that still matches reads "Reported just now by you". A
// report for an earlier day, or one the current balance has moved away from,
// says what was reported and for which day: "You reported 1,100.00 for
// Aug 30". The current balance sits right above, so pairing a bare date with
// it would claim the user reported a figure they never typed.
import type { Account } from '../types/account'
import { subDecimal } from './decimal'

export type ReportedLine =
  | { kind: 'none' }
  | { kind: 'when'; at: string }
  | { kind: 'amount'; at: string; amount: string; day: string | null }

type Fields = Pick<Account, 'balance' | 'last_observed_at' | 'last_observed_balance'>

export function reportedLine(a: Fields, today: string = localToday()): ReportedLine {
  const at = a.last_observed_at
  if (!at) return { kind: 'none' }
  const day = reportedDay(at, today)
  const reported = a.last_observed_balance
  if (reported == null) return { kind: 'when', at }
  const moved = subDecimal(reported, a.balance) !== '0'
  if (!day && !moved) return { kind: 'when', at }
  return { kind: 'amount', at, amount: subDecimal(reported, '0'), day }
}

// reportedDay is the YYYY-MM-DD a report is for, or null when it was taken
// "now". A past-dated report is pinned to midnight UTC of its day by the API
// (#669); a report of today's balance carries the time it was made.
export function reportedDay(at: string, today: string = localToday()): string | null {
  const iso = pinnedDay(at)
  return iso && iso < today ? iso : null
}

// pinnedDay is the calendar day of a time pinned to midnight UTC, which
// stands for that whole day wherever it is read, or null for a real moment.
export function pinnedDay(at: string): string | null {
  const d = new Date(at)
  return d.getTime() % 86_400_000 === 0 ? d.toISOString().slice(0, 10) : null
}

// formatReportedAt renders a report's day, or its day and time when it has one.
export function formatReportedAt(at: string): string {
  const day = pinnedDay(at)
  if (day) return formatReportedDay(day)
  const when = new Date(at)
  return when.toLocaleString(undefined, {
    month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit',
    year: when.getFullYear() === new Date().getFullYear() ? undefined : 'numeric',
  })
}

// formatReportedRange renders the days from one report to a later one: "Dec 8–18".
export function formatReportedRange(from: string, to: string): string {
  const [first, last] = [from, to].map((at) => {
    const day = pinnedDay(at)
    if (!day) return new Date(at)
    const [y, m, d] = day.split('-').map(Number)
    return new Date(y, m - 1, d)
  })
  const year = new Date().getFullYear()
  const thisYear = first.getFullYear() === year && last.getFullYear() === year
  return new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', year: thisYear ? undefined : 'numeric' })
    .formatRange(first, last).replace(/\s*–\s*/, '–')
}

// formatReportedDay renders a YYYY-MM-DD as "Aug 30", adding the year when it
// isn't the current one.
export function formatReportedDay(iso: string, today: string = localToday()): string {
  const [y, m, d] = iso.split('-').map(Number)
  const sameYear = iso.slice(0, 4) === today.slice(0, 4)
  return new Date(y, m - 1, d).toLocaleDateString(undefined, sameYear
    ? { month: 'short', day: 'numeric' }
    : { month: 'short', day: 'numeric', year: 'numeric' })
}

function localToday(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}
