// TimeAgo renders a relative time string for an ISO/RFC3339 timestamp with
// the exact value available as a tooltip and (for screen readers) on the
// underlying <time> element. Use this anywhere a TIMESTAMPTZ field reaches
// the UI — sync chips, audit logs, "Joined / Updated" labels, etc.
//
// Buckets:
//   < 60s   → "just now"
//   < 60m   → "Xm ago"
//   < 24h   → "Xh ago"
//   < 7d    → weekday name ("Tuesday")
//   < same year → "Mar 14"
//   otherwise   → "Mar 14, 2025"
//
// A time pinned to midnight UTC stands for a calendar day, not a moment: it
// keeps that day in every time zone and reads "today" while it lasts.
//
// Future times bucket symmetrically ("in Xm"). Anything older than ~6 months
// falls into the dated branch — bucketed "5mo ago" labels stop being useful
// once you can just show a calendar date.

import type { ReactElement } from 'react'
import { pinnedDay } from '../lib/reportedBalance'

type Props = {
  when: string | null | undefined
  className?: string
  /** Override Date.now() — only used by tests. */
  now?: () => number
}

export function TimeAgo({ when, className, now }: Props): ReactElement {
  if (!when) {
    return <span className={className}>—</span>
  }
  const t = Date.parse(when)
  if (Number.isNaN(t)) {
    return <span className={className}>—</span>
  }
  const nowMs = (now ?? Date.now)()
  const label = pinnedDay(when) ? formatDay(t, nowMs) : formatRelativeTime(t, nowMs)
  return (
    <time dateTime={when} title={when} className={className}>
      {label}
    </time>
  )
}

function formatRelativeTime(targetMs: number, nowMs: number): string {
  const diffSec = Math.round((targetMs - nowMs) / 1000)
  const absSec = Math.abs(diffSec)

  if (absSec < 60) return diffSec >= 0 ? 'just now' : 'just now'

  const absMin = Math.round(absSec / 60)
  if (absMin < 60) {
    return diffSec < 0 ? `${absMin}m ago` : `in ${absMin}m`
  }

  const absHr = Math.round(absMin / 60)
  if (absHr < 24) {
    return diffSec < 0 ? `${absHr}h ago` : `in ${absHr}h`
  }

  return formatDate(targetMs, nowMs, Math.round(absHr / 24))
}

// formatDay takes both days as midnight UTC, so no time zone can move them.
function formatDay(dayMs: number, nowMs: number): string {
  const now = new Date(nowMs)
  const today = Date.UTC(now.getFullYear(), now.getMonth(), now.getDate())
  const days = Math.abs(dayMs - today) / 86_400_000
  return days === 0 ? 'today' : formatDate(dayMs, today, days, 'UTC')
}

function formatDate(targetMs: number, nowMs: number, days: number, timeZone?: string): string {
  if (days < 7) {
    // Within a week: weekday name reads more naturally than "3d ago".
    // Past days say "Tuesday"; future days say "Tuesday" too — the year
    // and tooltip disambiguate.
    return new Intl.DateTimeFormat(undefined, { weekday: 'long', timeZone }).format(targetMs)
  }

  const year = new Intl.DateTimeFormat('en', { year: 'numeric', timeZone })
  return new Intl.DateTimeFormat(undefined, {
    month: 'short',
    day: 'numeric',
    year: year.format(targetMs) === year.format(nowMs) ? undefined : 'numeric',
    timeZone,
  }).format(targetMs)
}
