import type { ImportHistoryEntry, ImportJob } from '../../types/transaction'
import { jobFailureMessage } from './importFile'

export type ManifestState = 'reading' | 'ready' | 'needs_look' | 'already_imported' | 'failed' | 'imported'

export type ManifestRow = {
  key: string
  fileName: string
  job?: ImportJob
  // Local outcomes that have no waiting job of their own.
  local?: 'already_imported' | 'imported' | 'failed'
  // A reason discovered while saving or sending that overrides the job summary.
  localReason?: string
}

export function manifestState(row: ManifestRow): ManifestState {
  if (row.local === 'imported') return 'imported'
  if (row.local === 'already_imported') return 'already_imported'
  if (row.local === 'failed') return 'failed'
  const job = row.job
  if (!job) return 'reading'
  if (job.status === 'processing') return 'reading'
  if (job.status === 'failed') return 'failed'
  if (job.status === 'extracted') {
    if (job.summary?.state === 'ready' && !row.localReason) return 'ready'
    if (job.summary?.state === 'needs_look' || job.phase === 'columns') return 'needs_look'
    return 'needs_look'
  }
  if (job.status === 'completed') return 'imported'
  return 'reading'
}

export function manifestReason(row: ManifestRow): string {
  if (row.localReason) return row.localReason
  const job = row.job
  if (!job) return ''
  if (job.status === 'failed') return jobFailureMessage(job)
  if (job.summary?.reason) return job.summary.reason
  if (job.phase === 'columns') return 'Choose its columns to read this CSV.'
  if (job.status === 'extracted') return 'Open this file to review it.'
  return ''
}

export function statementDate(row: ManifestRow): string {
  const s = row.job?.summary
  if (s?.statement_date) return s.statement_date
  if (s?.period_end) return s.period_end
  const p = row.job?.preview?.statement
  if (p?.closing_date) return p.closing_date
  if (p?.period_end) return p.period_end
  const asOf = row.job?.preview?.closing_balance?.as_of
  return asOf ? asOf.slice(0, 10) : ''
}

export function periodRange(row: ManifestRow): { start: string; end: string } {
  const s = row.job?.summary
  if (s?.period_start || s?.period_end) return { start: s.period_start ?? '', end: s.period_end ?? '' }
  const p = row.job?.preview?.statement
  return { start: p?.period_start ?? '', end: p?.period_end ?? p?.closing_date ?? '' }
}

export function sortManifestRows(rows: ManifestRow[]): ManifestRow[] {
  return [...rows].sort((a, b) => {
    const da = statementDate(a)
    const db = statementDate(b)
    if (da && db && da !== db) return da.localeCompare(db)
    if (da && !db) return -1
    if (!da && db) return 1
    return a.fileName.localeCompare(b.fileName) || a.key.localeCompare(b.key)
  })
}

function dayParts(value: string): { y: number; m: number; d: number } | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})/.exec(value)
  if (!match) return null
  return { y: Number(match[1]), m: Number(match[2]), d: Number(match[3]) }
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

function shortDay(value: string, withYear: boolean): string {
  const p = dayParts(value)
  if (!p) return value
  return `${MONTHS[p.m - 1]} ${p.d}${withYear ? `, ${p.y}` : ''}`
}

export function formatStatementDay(value: string): string {
  return value ? shortDay(value, true) : ''
}

// formatPeriodRange keeps a statement period compact enough for two lines on a
// phone: the statement date on the row already carries the year.
export function formatPeriodRange(start: string, end: string): string {
  const a = start ? shortDay(start, false) : ''
  const b = end ? shortDay(end, false) : ''
  if (a && b && a !== b) return `${a} – ${b}`
  return b || a
}

// gapNotices names each stretch of missing monthly statements between two
// statements the account has, whether already imported or still pending.
export function gapNotices(rows: ManifestRow[], history: ImportHistoryEntry[]): string[] {
  const dates = new Set<string>()
  for (const row of rows) {
    if (row.local === 'already_imported') continue
    const day = statementDate(row)
    if (day) dates.add(day.slice(0, 10))
  }
  for (const entry of history) {
    if (entry.undone_at) continue
    if (entry.statement_date) dates.add(entry.statement_date.slice(0, 10))
  }
  const ordered = [...dates].sort()
  const out: string[] = []
  for (let i = 1; i < ordered.length; i++) {
    const prev = dayParts(ordered[i - 1])
    const next = dayParts(ordered[i])
    if (!prev || !next) continue
    const months = (next.y - prev.y) * 12 + (next.m - prev.m)
    if (months < 2) continue
    const missing = months - 1
    const sameYear = prev.y === next.y
    const from = shortDay(ordered[i - 1], !sameYear)
    const to = shortDay(ordered[i], true)
    out.push(`No ${missing === 1 ? 'statement' : 'statements'} between ${from} and ${to}`)
  }
  return out
}

export function manifestSummaryText(rows: ManifestRow[]): string {
  const counts = { reading: 0, ready: 0, needs_look: 0, failed: 0 }
  for (const row of rows) {
    const state = manifestState(row)
    if (state === 'reading' || state === 'ready' || state === 'needs_look' || state === 'failed') counts[state]++
  }
  const parts: string[] = []
  if (counts.ready) parts.push(`${counts.ready} Ready`)
  if (counts.needs_look) parts.push(`${counts.needs_look} needs a look`)
  if (counts.reading) parts.push(`${counts.reading} reading`)
  if (counts.failed) parts.push(`${counts.failed} could not be read`)
  return parts.join(' · ')
}
