import { useEffect, useState } from 'react'
import { discardImportJob, getImportJob, listImportActivity } from '../../api/imports'
import type { ImportJob } from '../../types/transaction'
import { LoadFailed } from '../LoadFailed'
import { PHASE_LABEL, jobFailureMessage, jobPhase, partRead } from '../import/importFile'
import { manifestReason, manifestState, manifestSummaryText, type ManifestRow } from '../import/manifest'

const POLL_MS = 2000

// AccountImports keeps every statement of the account that still needs the
// owner in sight: one being read, a preview that waits, and a failure that was
// neither dismissed nor tried again. Several waiting statements show as one
// count that opens the statement list.
export function AccountImports({ accountID, version, onOpen }: {
  accountID: number
  // Goes up when an import may have started or ended.
  version: number
  onOpen: (job?: ImportJob) => void
}) {
  const [jobs, setJobs] = useState<ImportJob[]>([])
  const [loadFailed, setLoadFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [undismissed, setUndismissed] = useState<number | null>(null)

  useEffect(() => {
    let live = true
    listImportActivity(accountID)
      .then(({ active, failed }) => {
        if (!live) return
        setJobs([...active, ...failed.filter((job) => job.attention)])
        setLoadFailed(false)
      })
      .catch(() => { if (live) setLoadFailed(true) })
    return () => { live = false }
  }, [accountID, version, attempt])

  // Only the readings that run are asked again, and each answer goes straight
  // into view. One that was imported or put away elsewhere leaves it.
  const reading = jobs.filter((job) => job.status === 'processing').map((job) => job.id).join()
  useEffect(() => {
    if (!reading) return
    let live = true
    let timer = 0
    const tick = async () => {
      try {
        const next = await Promise.all(reading.split(',').map((id) => getImportJob(Number(id))))
        if (!live) return
        setJobs((shown) => shown
          .map((job) => next.find((n) => n.id === job.id) ?? job)
          .filter((job) => job.status !== 'completed' && !job.discarded_at))
      } catch { /* The next one can still get through. */ }
      if (live) timer = window.setTimeout(() => void tick(), POLL_MS)
    }
    timer = window.setTimeout(() => void tick(), POLL_MS)
    return () => {
      live = false
      window.clearTimeout(timer)
    }
  }, [reading])

  const dismiss = async (job: ImportJob) => {
    setUndismissed(null)
    try {
      await discardImportJob(job.id)
      setJobs((shown) => shown.filter((j) => j.id !== job.id))
    } catch {
      setUndismissed(job.id)
    }
  }

  if (loadFailed) return <LoadFailed what="statement imports" retry={() => setAttempt((n) => n + 1)} />
  if (jobs.length === 0) return null
  const rowOf = (job: ImportJob): ManifestRow => ({ key: `job-${job.id}`, fileName: job.file_name || 'Statement', job })
  if (jobs.length > 1) {
    const rows = jobs.map(rowOf)
    return (
      <ul aria-label="Statement imports" className="mb-4 space-y-2">
        <li className="note note-info flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <div role="status" className="min-w-0 flex-1 basis-60">
            <p className="font-medium wrap-anywhere">{jobs.length} statements to review</p>
            <p className="mt-0.5">{manifestSummaryText(rows)}</p>
          </div>
          <button type="button" onClick={() => onOpen()} className="btn btn-sm">Review statements</button>
        </li>
      </ul>
    )
  }
  const job = jobs[0]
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
