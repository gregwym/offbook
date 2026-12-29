import { useState } from 'react'
import { AlertTriangle } from 'lucide-react'
import { undoImport } from '../../api/imports'
import type { ImportHistoryEntry, ImportJob } from '../../types/transaction'
import { AmountDisplay } from '../AmountDisplay'
import { LoadFailed } from '../LoadFailed'
import { TimeAgo } from '../TimeAgo'
import { OpeningEffects } from '../ImportDecisions'
import { PHASE_LABEL, isNotUndoable, jobFailureMessage, jobPhase, partRead, undoErrMsg } from './importFile'

// ImportHistoryList is the per-account audit of imports (#376): what was
// imported when, row outcomes, and whether it reconciled to the statement's own
// total. A mismatch is called out in amber, and an attempt that failed says why.
export function ImportHistoryList({
  entries,
  active,
  failed,
  loadFailed,
  currency,
  onUndone,
  onRefresh,
  onResume,
  busy,
}: {
  entries: ImportHistoryEntry[] | null
  active: ImportJob[] | null
  failed: ImportJob[]
  loadFailed: boolean
  currency?: string
  onUndone: (entry: ImportHistoryEntry) => void
  onRefresh: () => void
  onResume: (job: ImportJob) => void
  busy: boolean
}) {
  // Inline two-step undo: one entry at a time is "confirming"; errors stay on
  // the entry that failed so the user can retry.
  const [confirming, setConfirming] = useState<number | null>(null)
  const [undoing, setUndoing] = useState<number | null>(null)
  const [undoError, setUndoError] = useState<{ jobID: number; message: string } | null>(null)
  const [impact, setImpact] = useState<ImportHistoryEntry>()
  const undo = async (jobID: number, preview = false) => {
    setUndoing(jobID)
    setUndoError(null)
    try {
      if (preview) {
        setImpact(await undoImport(jobID, { preview: true }))
        setConfirming(jobID)
        return
      }
      onUndone(await undoImport(jobID, impact?.job_id === jobID ? { version: impact.version } : undefined))
      setImpact(undefined)
      setConfirming(null)
    } catch (err) {
      setUndoError({ jobID, message: undoErrMsg(err) })
      if (isNotUndoable(err)) {
        setConfirming(null)
        onRefresh()
      }
    } finally {
      setUndoing(null)
    }
  }
  if (entries === null && active === null) {
    return <p className="text-xs text-sub">Loading import history…</p>
  }
  if (loadFailed) {
    return <LoadFailed what="import history" retry={onRefresh} />
  }
  const activeJobs = active ?? []
  const history = entries ?? []
  return (
    <section aria-label="Import history" id="import-history">
      {activeJobs.length > 0 && (
        <div className="mb-3">
          <h3 className="eyebrow mb-1">In progress and awaiting preview</h3>
          <ul className="divide-y divide-line rounded-lg border border-accent/35 bg-tint/50 text-sm">
            {activeJobs.map((job) => (
              <li key={job.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
                <div>
                  <p className="font-medium text-ink break-all">{job.file_name || `${job.source.toUpperCase()} extraction`}</p>
                  <p className="text-xs text-sub">
                    {job.status === 'processing'
                      ? [`${PHASE_LABEL[jobPhase(job)]}…`, partRead(job)].filter(Boolean).join(' ')
                      : job.phase === 'columns' ? 'Its columns have to be chosen' : 'Preview ready to review'}
                    {' · '}nothing has been posted to the ledger
                  </p>
                </div>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => onResume(job)}
                  className="btn btn-sm btn-tint"
                >
                  Resume preview
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
      {failed.length > 0 && (
        <div className="mb-3">
          <h3 className="eyebrow mb-1">Could not be read</h3>
          <ul className="divide-y divide-line rounded-lg border border-line text-sm">
            {failed.map((job) => (
              <li key={job.id} className="px-3 py-2">
                <div className="flex flex-wrap items-baseline justify-between gap-x-3">
                  <span className="font-medium text-ink break-all">{job.file_name || `${job.source.toUpperCase()} import`}</span>
                  <span className="text-xs text-sub"><TimeAgo when={job.updated_at} /></span>
                </div>
                <p className="mt-0.5 text-xs text-sub">{jobFailureMessage(job)}</p>
                <button type="button" disabled={busy} onClick={() => onResume(job)} className="btn btn-sm mt-1">Try again</button>
              </li>
            ))}
          </ul>
        </div>
      )}
      <h3 className="eyebrow mb-1">Previous imports</h3>
      {history.length === 0 ? (
        <p className="text-xs text-sub">No completed imports into this account yet.</p>
      ) : (
      <ul className="divide-y divide-line rounded-lg border border-line text-sm">
        {history.map((e) => (
          <li key={e.job_id} className="px-3 py-2">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3">
              <span className="font-medium text-ink break-all">{e.file_name || `${e.source.toUpperCase()} import`}</span>
              <span className="text-xs text-sub"><TimeAgo when={e.imported_at} /></span>
            </div>
            <div className="mt-0.5 text-xs text-sub">
              {e.rows_total === 0 ? 'Reported balances, no transactions' : `${e.rows_imported} imported · ${e.rows_duplicate} duplicate`}
              {!!e.left_out && ` · ${e.left_out} left out`}
              {e.rows_error > 0 && <span className="text-loss"> · {e.rows_error} error</span>}
            </div>
            {e.undone_at ? (
              <p className="mt-0.5 text-xs text-sub">
                Undone <TimeAgo when={e.undone_at} />
                {e.rows_total > 0 && <> — {e.rows_undone ?? 0} transaction{e.rows_undone === 1 ? '' : 's'} removed</>}.
                You can import this statement again.
              </p>
            ) : e.can_undo ? (
              confirming === e.job_id ? (
                <div className="mt-1 flex flex-wrap items-center gap-2 text-xs">
                  <span className="text-body">
                    {e.rows_total === 0
                      ? 'Remove the balances this file reported?'
                      : `Remove this file’s evidence and ${impact?.rows_undone ?? (impact ? 0 : e.rows_imported)} transactions? ${impact?.preserved ?? 0} edited or otherwise supported entries will stay.`}
                    {!!e.left_out && ` ${e.left_out === 1 ? 'The entry it left out counts' : `The ${e.left_out} entries it left out count`} again.`}
                  </span>
                  {impact?.balance && impact.balance.before !== impact.balance.after && (
                    <span className="text-body">
                      The account balance goes from <AmountDisplay amount={impact.balance.before} currency={currency} /> to <AmountDisplay amount={impact.balance.after} currency={currency} />.
                    </span>
                  )}
                  {impact && <OpeningEffects changes={impact.changes} />}
                  <button
                    type="button"
                    onClick={() => void undo(e.job_id)}
                    disabled={undoing === e.job_id}
                    className="btn btn-sm btn-quiet-danger"
                  >
                    {undoing === e.job_id ? 'Removing…' : 'Yes, undo import'}
                  </button>
                  <button
                    type="button"
                    onClick={() => { setConfirming(null); setUndoError(null) }}
                    disabled={undoing === e.job_id}
                    className="btn btn-sm"
                  >
                    Keep
                  </button>
                </div>
              ) : (
                <button
                  type="button"
                  disabled={undoing != null}
                  onClick={() => {
                    setImpact(undefined)
                    setUndoError(null)
                    if (e.preview_available) void undo(e.job_id, true)
                    else setConfirming(e.job_id)
                  }}
                  className="btn btn-sm mt-1"
                >
                  Undo import
                </button>
              )
            ) : e.undo_blocked_by ? (
              <BlockedUndoNote blocker={history.find((b) => b.job_id === e.undo_blocked_by)} />
            ) : e.rows_imported > 0 ? (
              <p className="mt-0.5 text-xs text-sub">Imported before undo was available, so it can’t be undone here.</p>
            ) : null}
            {undoError?.jobID === e.job_id && (
              <p role="alert" className="mt-1 text-xs text-loss">Couldn’t undo: {undoError.message}</p>
            )}
            {e.reconciled === true && <p className="mt-0.5 text-xs text-gain">✓ Matched statement total</p>}
            {e.reconciled === false && (
              <p className="mt-0.5 flex items-start gap-1 text-xs font-medium text-warn">
                <AlertTriangle size={12} className="mt-0.5 shrink-0" />
                <span>
                  Didn’t match statement total
                  {e.difference ? <> — off by <AmountDisplay amount={e.difference} currency={currency} /></> : null}
                </span>
              </p>
            )}
          </li>
        ))}
      </ul>
      )}
    </section>
  )
}

// BlockedUndoNote explains, before any click, why an older statement can't be
// undone yet: a newer import set the account's balance after it (#489, #522).
function BlockedUndoNote({ blocker }: { blocker?: ImportHistoryEntry }) {
  const name = blocker ? (blocker.file_name || `${blocker.source.toUpperCase()} import`) : 'the newer import'
  return (
    <p className="mt-0.5 text-xs text-sub">
      To undo this one, first undo{' '}
      <span className="font-medium text-ink break-words">{blocker ? `“${name}”` : name}</span>
      {blocker && <> (<TimeAgo when={blocker.imported_at} />)</>} — it set this account’s balance
      after this statement.
    </p>
  )
}
