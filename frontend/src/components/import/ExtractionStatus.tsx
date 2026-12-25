import { PHASE_LABEL, type ExtractionPhase } from './importFile'

export function ExtractionStatus({ phase, fileName, jobID }: { phase: ExtractionPhase; fileName: string; jobID?: number }) {
  const failed = phase === 'failed'
  return (
    <div role="status" aria-live="polite" className={`rounded-md border px-3 py-3 text-sm ${failed ? 'border-loss/30 bg-loss-wash text-loss' : 'border-accent/35 bg-tint text-ink'}`}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="font-medium">{PHASE_LABEL[phase]}{failed ? '' : '…'}</p>
        {jobID != null && <span className="text-xs">Job #{jobID}</span>}
      </div>
      {!failed && <p className="mt-1">Reading “{fileName}”.</p>}
      {!failed && jobID != null && (
        <p className="mt-1 text-xs text-accent">You can close this dialog. The reading keeps running and appears in this account’s import history as Resume preview. Nothing is posted until you import it.</p>
      )}
    </div>
  )
}
