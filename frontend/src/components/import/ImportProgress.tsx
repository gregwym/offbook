import { Check } from 'lucide-react'
import type { ImportJob } from '../../types/transaction'
import { PHASE_LABEL, pagesRead, type ExtractionPhase } from './importFile'

const STEPS: ExtractionPhase[] = ['uploading', 'reading', 'checking']
const STEP_NAME: Record<ExtractionPhase, string> = { uploading: 'Upload', reading: 'Read', checking: 'Check' }

// ImportProgress shows from the click how far a statement is. It belongs under
// a title that stays in view, so a phone shows it without scrolling.
export function ImportProgress({ phase, fileName, job, leavable }: {
  phase: ExtractionPhase
  fileName: string
  job: ImportJob | null
  // The server has the file, so the window can go.
  leavable: boolean
}) {
  const at = STEPS.indexOf(phase)
  const pages = pagesRead(job)
  const { processed_pages: done = 0, page_count: total = 0 } = job?.statement ?? {}
  const share = pages && phase === 'reading' ? Math.round(100 * done / total) : 50
  return (
    <div className="mt-3">
      <ol aria-label="Import progress" className="grid grid-cols-3 gap-2 text-xs">
        {STEPS.map((step, i) => (
          <li key={step} aria-current={i === at ? 'step' : undefined} className={i === at ? 'font-semibold text-accent' : i < at ? 'text-body' : 'text-sub'}>
            <span className="mb-1.5 block h-1.5 overflow-hidden rounded-full bg-line">
              {i <= at && <span className={`block h-full rounded-full bg-accent transition-[width] ${i === at ? 'animate-pulse' : ''}`} style={{ width: `${i === at ? share : 100}%` }} />}
            </span>
            {i < at && <Check size={12} className="mr-1 inline" aria-hidden="true" />}
            {STEP_NAME[step]}
          </li>
        ))}
      </ol>
      <p role="status" className="mt-2 text-[0.8125rem] text-body">
        {PHASE_LABEL[phase]} “{fileName}”{pages && ` · ${pages}`}…
        {leavable && ' You can close this window. The account’s page shows how it goes.'}
      </p>
    </div>
  )
}
