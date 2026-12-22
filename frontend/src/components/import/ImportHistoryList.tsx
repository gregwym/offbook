import { useState } from 'react'
import { AlertTriangle } from 'lucide-react'
import { undoImport } from '../../api/transactions'
import type { ImportHistoryEntry, ImportJob } from '../../types/transaction'
import { AmountDisplay } from '../AmountDisplay'
import { OpeningEffects } from '../ImportDecisions'
import { isNotUndoable, undoErrMsg } from './importFile'

// ImportHistoryList is the per-account audit of committed imports (#376): what
// was imported when, row outcomes, and whether it reconciled to the statement's
// own total. A mismatch is called out in amber, never buried.
export function ImportHistoryList({
  accountID,
  entries,
  active,
  failed,
  currency,
  onUndone,
  onRefused,
  onResume,
  busy,
}: {
  accountID: number
  entries: ImportHistoryEntry[] | null
  active: ImportJob[] | null
  failed: boolean
  currency?: string
  onUndone: (entry: ImportHistoryEntry) => void
  onRefused: () => void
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
        setImpact(await undoImport(accountID, jobID, { preview: true }))
        setConfirming(jobID)
        return
      }
      onUndone(await undoImport(accountID, jobID, impact?.job_id === jobID ? { version: impact.version } : undefined))
      setImpact(undefined)
      setConfirming(null)
    } catch (err) {
      setUndoError({ jobID, message: undoErrMsg(err) })
      if (isNotUndoable(err)) {
        setConfirming(null)
        onRefused()
      }
    } finally {
      setUndoing(null)
    }
  }
  if (entries === null && active === null) {
    return <p className="text-xs text-gray-500">Loading import history…</p>
  }
  if (failed) {
    return <p className="text-xs text-red-600">Couldn’t load import history.</p>
  }
  const activeJobs = active ?? []
  const history = entries ?? []
  return (
    <section aria-label="Import history" id="import-history">
      {activeJobs.length > 0 && (
        <div className="mb-3">
          <h3 className="mb-1 text-xs font-medium uppercase text-gray-500">In progress and awaiting preview</h3>
          <ul className="divide-y divide-gray-100 rounded-md border border-indigo-200 bg-indigo-50/50 text-sm">
            {activeJobs.map((job) => (
              <li key={job.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
                <div>
                  <p className="font-medium text-gray-800 break-all">{job.file_name || `${job.source.toUpperCase()} extraction`}</p>
                  <p className="text-xs text-gray-600">
                    {job.status === 'processing'
                      ? job.phase === 'checking' ? 'Checking the extracted rows…' : 'Extracting…'
                      : 'Preview ready to review'}
                    {' · '}nothing has been posted to the ledger
                  </p>
                </div>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => onResume(job)}
                  className="rounded border border-indigo-300 bg-surface px-2 py-1 text-xs font-medium text-indigo-700 disabled:opacity-50"
                >
                  Resume preview
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
      <h3 className="mb-1 text-xs font-medium uppercase text-gray-500">Previous imports</h3>
      {history.length === 0 ? (
        <p className="text-xs text-gray-500">No completed imports into this account yet.</p>
      ) : (
      <ul className="divide-y divide-gray-100 rounded-md border border-gray-200 text-sm">
        {history.map((e) => (
          <li key={e.job_id} className="px-3 py-2">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3">
              <span className="font-medium text-gray-800 break-all">{e.file_name || `${e.source.toUpperCase()} import`}</span>
              <span className="text-xs text-gray-500">{new Date(e.imported_at).toLocaleDateString()}</span>
            </div>
            <div className="mt-0.5 text-xs text-gray-600">
              {e.rows_imported} imported · {e.rows_duplicate} duplicate
              {e.rows_error > 0 && <span className="text-red-600"> · {e.rows_error} error</span>}
            </div>
            {e.undone_at ? (
              <p className="mt-0.5 text-xs text-gray-500">
                Undone {new Date(e.undone_at).toLocaleDateString()} — {e.rows_undone ?? 0} transaction{e.rows_undone === 1 ? '' : 's'} removed.
                You can import this statement again.
              </p>
            ) : e.can_undo ? (
              confirming === e.job_id ? (
                <div className="mt-1 flex flex-wrap items-center gap-2 text-xs">
                  <span className="text-gray-700">Remove this file’s evidence and {impact?.rows_undone ?? (impact ? 0 : e.rows_imported)} transactions? {impact?.preserved ?? 0} edited or otherwise supported entries will stay.</span>
                  {impact && <OpeningEffects changes={impact.changes} />}
                  <button
                    type="button"
                    onClick={() => void undo(e.job_id)}
                    disabled={undoing === e.job_id}
                    className="rounded border border-red-300 bg-red-50 px-2 py-1 font-medium text-red-700 disabled:opacity-50"
                  >
                    {undoing === e.job_id ? 'Removing…' : 'Yes, undo import'}
                  </button>
                  <button
                    type="button"
                    onClick={() => { setConfirming(null); setUndoError(null) }}
                    disabled={undoing === e.job_id}
                    className="rounded border border-gray-300 px-2 py-1 text-gray-700"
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
                  className="mt-1 rounded border border-gray-300 px-2 py-1 text-xs text-gray-700 hover:bg-gray-50"
                >
                  Undo import
                </button>
              )
            ) : e.undo_blocked_by ? (
              <BlockedUndoNote blocker={history.find((b) => b.job_id === e.undo_blocked_by)} />
            ) : e.rows_imported > 0 ? (
              <p className="mt-0.5 text-xs text-gray-500">Imported before undo was available, so it can’t be undone here.</p>
            ) : null}
            {undoError?.jobID === e.job_id && (
              <p role="alert" className="mt-1 text-xs text-red-600">Couldn’t undo: {undoError.message}</p>
            )}
            {e.reconciled === true && <p className="mt-0.5 text-xs text-emerald-700">✓ Matched statement total</p>}
            {e.reconciled === false && (
              <p className="mt-0.5 flex items-start gap-1 text-xs font-medium text-amber-700">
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
    <p className="mt-0.5 text-xs text-gray-600">
      To undo this one, first undo{' '}
      <span className="font-medium text-gray-800 break-words">{blocker ? `“${name}”` : name}</span>
      {blocker && <> ({new Date(blocker.imported_at).toLocaleDateString()})</>} — it set this account’s balance
      after this statement.
    </p>
  )
}
