import { useEffect, useRef, useState } from 'react'
import { requestImportActivity } from '../../api/importActivity'
import { discardImportJob } from '../../api/imports'
import type { ImportJob } from '../../types/transaction'
import { LoadFailed } from '../LoadFailed'
import { PHASE_LABEL, jobFailureMessage, jobPhase, partRead } from '../import/importFile'
import { manifestReason, manifestState, manifestSummaryText, type ManifestRow } from '../import/manifest'
import { useReadingJobs } from '../import/useReadingJobs'

// AccountImports keeps every statement of the account that still needs the
// owner in sight: one being read, a preview that waits, and a failure the
// server still lists. Several waiting statements show as one count that opens
// the statement list.
export function AccountImports({ accountID, version, onOpen }: {
  accountID: number
  // Goes up when an import may have started or ended.
  version: number
  onOpen: (job?: ImportJob) => void
}) {
  const [jobs, setJobs] = useState<ImportJob[]>([])
  const [jobsFor, setJobsFor] = useState(accountID)
  const [loadFailed, setLoadFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [undismissed, setUndismissed] = useState<number | null>(null)
  const [updating, setUpdating] = useState(false)
  const seenVersion = useRef(version)
  const freshRequest = useRef(false)

  useEffect(() => {
    let live = true
    const fresh = freshRequest.current || seenVersion.current !== version
    freshRequest.current = false
    seenVersion.current = version
    Promise.resolve().then(() => { if (live) setUpdating(true) })
    requestImportActivity(accountID, { fresh })
      .then(({ active, failed }) => {
        if (!live) return
        setJobsFor(accountID)
        setJobs([...active, ...failed])
        setLoadFailed(false)
        setUpdating(false)
      })
      .catch(() => { if (live) { setLoadFailed(true); setUpdating(false) } })
    return () => { live = false }
  }, [accountID, version, attempt])

  // Another account's statements are not shown and not asked for while its
  // list loads.
  const shown = jobsFor === accountID ? jobs : []

  // Only the readings that run are asked again, and each answer goes straight
  // into view. One that was imported or put away elsewhere leaves it.
  useReadingJobs(shown.filter((job) => job.status === 'processing').map((job) => job.id), (next) => {
    setJobs((list) => list
      .map((job) => next.find((n) => n.id === job.id) ?? job)
      .filter((job) => job.status !== 'completed' && !job.discarded_at))
  })

  const dismiss = async (job: ImportJob) => {
    setUndismissed(null)
    try {
      await discardImportJob(job.id)
      setJobs((shown) => shown.filter((j) => j.id !== job.id))
      freshRequest.current = true
      setAttempt((n) => n + 1)
    } catch {
      setUndismissed(job.id)
    }
  }

  if (loadFailed) return <LoadFailed what="statement imports" retry={() => setAttempt((n) => n + 1)} />
  if (shown.length === 0) return null
  const rowOf = (job: ImportJob): ManifestRow => ({ key: `job-${job.id}`, fileName: job.file_name || 'Statement', job })
  if (shown.length > 1) {
    const rows = shown.map(rowOf)
    return (
      <ul aria-label="Statement imports" className="mb-4 space-y-2">
        <li className="note note-info flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <div role="status" className="min-w-0 flex-1 basis-60">
            <p className="font-medium wrap-anywhere">{shown.length} statements to review</p>
            <p className="mt-0.5">{manifestSummaryText(rows)}</p>
            {updating && <p className="mt-0.5 text-xs text-sub">Updating…</p>}
          </div>
          <button type="button" onClick={() => onOpen()} className="btn btn-sm">Review statements</button>
        </li>
      </ul>
    )
  }
  const job = shown[0]
  const name = job.file_name || 'Statement'
  const row = rowOf(job)
  const state = manifestState(row)
  const failed = state === 'failed'
  const ready = state === 'ready'
  const readingNow = state === 'reading'
  return (
    <ul aria-label="Statement imports" className="mb-4 space-y-2">
      <li className={`note flex flex-wrap items-center justify-between gap-x-4 gap-y-2 ${failed ? 'note-error' : ready ? 'note-ok' : 'note-info'}`}>
        <div role="status" className="min-w-0 flex-1 basis-60">
          <p className="font-medium wrap-anywhere">
            {failed ? `Could not read “${name}”`
              : ready ? `“${name}” is Ready`
                : readingNow ? `${PHASE_LABEL[jobPhase(job)]} “${name}”…`
                  : `“${name}” needs a look`}
          </p>
          <p className="mt-0.5">
            {failed ? jobFailureMessage(job)
              : ready ? 'Nothing is in your ledger until you import it.'
                : readingNow ? partRead(job) ?? 'A long statement can take several minutes.'
                  : manifestReason(row)}
          </p>
          {updating && <p className="mt-0.5 text-xs text-sub">Updating…</p>}
          {undismissed === job.id && <p role="alert" className="mt-0.5 font-medium">Couldn’t dismiss this. Try again.</p>}
        </div>
        <div className="flex gap-2">
          {failed && <button type="button" onClick={() => void dismiss(job)} className="btn btn-sm">Dismiss</button>}
          <button type="button" onClick={() => onOpen(job)} className="btn btn-sm">
            {failed ? 'Try again' : ready || state === 'needs_look' ? 'Review' : 'Show progress'}
          </button>
        </div>
      </li>
    </ul>
  )
}
