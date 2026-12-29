import { useEffect, useState } from 'react'
import { discardImportJob, getImportJob, listImportActivity } from '../../api/imports'
import type { ImportJob } from '../../types/transaction'
import { LoadFailed } from '../LoadFailed'
import { PHASE_LABEL, jobFailureMessage, jobPhase, partRead } from '../import/importFile'

const POLL_MS = 2000

// AccountImports keeps every statement of the account that still needs the
// owner in sight: one being read, a preview that waits, and a failure that was
// neither dismissed nor tried again.
export function AccountImports({ accountID, version, onOpen }: {
  accountID: number
  // Goes up when an import may have started or ended.
  version: number
  onOpen: (job: ImportJob) => void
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
  return (
    <ul aria-label="Statement imports" className="mb-4 space-y-2">
      {jobs.map((job) => {
        const name = job.file_name || 'Statement'
        const failed = job.status === 'failed'
        const ready = job.status === 'extracted'
        return (
          <li key={job.id} className={`note flex flex-wrap items-center justify-between gap-x-4 gap-y-2 ${failed ? 'note-error' : ready ? 'note-ok' : 'note-info'}`}>
            <div role="status" className="min-w-0 flex-1 basis-60">
              <p className="font-medium wrap-anywhere">
                {failed ? `Could not read “${name}”` : ready ? (job.phase === 'columns' ? `“${name}” needs its columns chosen` : `“${name}” is ready to review`) : `${PHASE_LABEL[jobPhase(job)]} “${name}”…`}
              </p>
              <p className="mt-0.5">
                {failed ? jobFailureMessage(job) : ready ? 'Nothing is in your ledger until you import it.' : partRead(job) ?? 'A long statement can take several minutes.'}
              </p>
              {undismissed === job.id && <p role="alert" className="mt-0.5 font-medium">Couldn’t dismiss this. Try again.</p>}
            </div>
            <div className="flex gap-2">
              {failed && <button type="button" onClick={() => void dismiss(job)} className="btn btn-sm">Dismiss</button>}
              <button type="button" onClick={() => onOpen(job)} className="btn btn-sm">
                {failed ? 'Try again' : ready ? 'Review' : 'Show progress'}
              </button>
            </div>
          </li>
        )
      })}
    </ul>
  )
}
