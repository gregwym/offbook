import { AlertTriangle, CheckCircle2, Clock } from 'lucide-react'
import { StatementDifferenceLine } from './BalancePlan'
import { AmountDisplay } from '../AmountDisplay'
import { differencesToShow } from '../../lib/statementDifferences'
import type { ImportHistoryEntry } from '../../types/transaction'
import { partRead } from './importFile'
import {
  formatPeriodRange,
  formatStatementDay,
  gapNotices,
  manifestReason,
  manifestState,
  periodRange,
  statementDate,
  type ManifestRow,
  type ManifestState,
} from './manifest'

const STATUS_TEXT: Record<ManifestState, string> = {
  reading: 'Reading…',
  ready: 'Ready',
  needs_look: 'Needs a look',
  already_imported: 'Already imported',
  failed: 'Could not be read',
  imported: 'Imported',
}

function Status({ state }: { state: ManifestState }) {
  const style = state === 'ready' || state === 'imported' ? 'text-gain'
    : state === 'needs_look' || state === 'failed' ? 'text-warn'
      : state === 'reading' ? 'text-accent' : 'text-sub'
  return (
    <span className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-xs font-semibold ${style}`}>
      {state === 'ready' || state === 'imported' ? <CheckCircle2 size={14} aria-hidden="true" />
        : state === 'needs_look' || state === 'failed' ? <AlertTriangle size={14} aria-hidden="true" />
          : state === 'reading' ? <Clock size={14} aria-hidden="true" /> : null}
      {STATUS_TEXT[state]}
    </span>
  )
}

function Range({ row }: { row: ManifestRow }) {
  const { start, end } = periodRange(row)
  const text = formatPeriodRange(start, end)
  if (!text) return null
  return <span className="whitespace-nowrap">{text}</span>
}

// ImportManifest is the account's pending statements: one row per file, sorted
// by statement date, with what each will add and whether it is Ready.
export function ImportManifest({ rows, history, updating = false, busy, dismissing, dismissFailed, onOpen, onDismiss }: {
  rows: ManifestRow[]
  history: ImportHistoryEntry[]
  updating?: boolean
  busy: boolean
  dismissing: number | null
  dismissFailed: number | null
  onOpen: (row: ManifestRow) => void
  onDismiss: (row: ManifestRow) => void
}) {
  const gaps = gapNotices(rows, history)
  return (
    <section aria-label="Pending statements" aria-busy={updating} className="space-y-3">
      {updating && <p role="status" className="text-xs text-sub">Updating…</p>}
      {gaps.map((gap) => (
        <p key={gap} role="status" className="note note-warn text-xs">{gap}.</p>
      ))}
      <ul className="divide-y divide-line rounded-xl border border-line bg-surface text-sm">
        {rows.map((row) => {
          const state = manifestState(row)
          const reason = manifestReason(row)
          const date = statementDate(row)
          const summary = row.job?.summary
          const closing = summary?.closing_balance ?? row.job?.preview?.closing_balance?.reported
          const currency = summary?.currency ?? row.job?.preview?.statement?.currency ?? ''
          const newCount = summary?.new_count ?? row.job?.preview?.new_count ?? 0
          const openable = !!row.job && state !== 'imported' && state !== 'already_imported'
          const detail = state === 'ready' || state === 'imported'
          // A saved statement is no longer waiting for earlier files, so its
          // old deferred hint is stale; unsaved rows keep it.
          const differences = state === 'imported'
            ? summary?.differences?.filter((d) => !d.deferred)
            : summary?.differences
          const progress = state === 'reading' && row.job ? partRead(row.job) : null
          return (
            <li key={row.key}>
              <div className="flex flex-wrap items-start">
                <button
                  type="button"
                  disabled={busy || !openable}
                  onClick={() => onOpen(row)}
                  aria-label={`${row.fileName} · ${STATUS_TEXT[state]}`}
                  className={`block min-w-0 flex-1 px-3 py-2.5 text-left transition-colors ${openable && !busy ? 'hover:bg-tint disabled:opacity-100' : 'disabled:opacity-100'}`}
                >
                  <span className="flex flex-wrap items-start justify-between gap-x-3 gap-y-1">
                    <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
                      {date && <span className="whitespace-nowrap font-medium text-ink">{formatStatementDay(date)}</span>}
                      <span className={`min-w-0 break-words ${date ? 'text-xs text-sub' : 'font-medium text-ink'}`}>{row.fileName}</span>
                    </span>
                    <Status state={state} />
                  </span>
                  <span className="mt-1 block text-xs text-body">
                    {detail ? (
                      <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                        <Range row={row} />
                        {!!summary && <RangeSeparator enabled={!!(summary.period_start || summary.period_end)} />}
                        <span className="whitespace-nowrap">{newCount} new</span>
                        {closing != null && closing !== '' && <>
                          <span aria-hidden="true">·</span>
                          <span className="whitespace-nowrap">closing <AmountDisplay amount={closing} currency={currency || undefined} signed /></span>
                        </>}
                      </span>
                    ) : state === 'reading' ? (
                      <span>{progress ?? 'Reading the statement…'}</span>
                    ) : reason ? (
                      <span className={state === 'needs_look' || state === 'failed' ? 'text-warn' : 'text-sub'}>{reason}</span>
                    ) : null}
                  </span>
                  {differencesToShow(differences).map((d, i) => (
                    <span key={`${d.day}-${d.kind}-${i}`} className="mt-1 block text-xs text-warn">
                      <StatementDifferenceLine d={d} currency={currency || undefined} />
                    </span>
                  ))}
                </button>
                {state === 'failed' && row.job && (
                  <button
                    type="button"
                    disabled={busy || dismissing != null}
                    onClick={() => onDismiss(row)}
                    className="btn btn-sm mr-3 mt-2.5 shrink-0"
                  >
                    {dismissing === row.job.id ? 'Dismissing…' : 'Dismiss'}
                  </button>
                )}
              </div>
              {state === 'failed' && row.job && dismissFailed === row.job.id && (
                <p role="alert" className="px-3 pb-2.5 text-xs text-loss">Couldn’t dismiss this. Try again.</p>
              )}
            </li>
          )
        })}
      </ul>
    </section>
  )
}

function RangeSeparator({ enabled }: { enabled: boolean }) {
  if (!enabled) return null
  return <span aria-hidden="true">·</span>
}
