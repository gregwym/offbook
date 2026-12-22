import { PHASE_LABEL, type ExtractionPhase } from './importFile'

export function ExtractionStatus({ phase, fileName, jobID }: { phase: ExtractionPhase; fileName: string; jobID?: number }) {
  const failed = phase === 'failed'
  return (
    <div role="status" aria-live="polite" className={`rounded-md border px-3 py-3 text-sm ${failed ? 'border-red-200 bg-red-50 text-red-800' : 'border-indigo-200 bg-indigo-50 text-indigo-950'}`}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="font-medium">{PHASE_LABEL[phase]}{failed ? '' : '…'}</p>
        {jobID != null && <span className="text-xs">Job #{jobID}</span>}
      </div>
      {!failed && <p className="mt-1">Reading “{fileName}”.</p>}
      {!failed && jobID != null && (
        <p className="mt-1 text-xs text-indigo-800">You can close this dialog. The reading keeps running and appears in this account’s import history as Resume preview. Nothing is posted until you import it.</p>
      )}
    </div>
  )
}
