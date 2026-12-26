import type { PriorImport } from '../../types/transaction'
import { TimeAgo } from '../TimeAgo'

// AlreadyImported stops before a second paid reading of the same document; the
// owner can still ask for one.
export function AlreadyImported({ prior, disabled, onShowHistory, onExtractAgain, local = false }: {
  prior: PriorImport | null
  disabled: boolean
  onShowHistory: () => void
  onExtractAgain: () => void
  local?: boolean
}) {
  return (
    <div role="alert" className="note note-warn">
      <p className="font-medium">You already imported this exact statement. Nothing was sent.</p>
      <p className="mt-0.5">
        {prior?.file_name ? `Previous file: “${prior.file_name}”` : 'A matching import is in this account’s history.'}
        {prior?.imported_at && <> · imported <TimeAgo when={prior.imported_at} /></>}
      </p>
      <button
        type="button"
        onClick={onShowHistory}
        className="btn btn-sm btn-primary mt-2"
      >
        View previous import
      </button>
      <details className="mt-2 text-xs">
        <summary className="cursor-pointer font-medium">Extract again</summary>
        <p className="mt-1">
          {local
            ? 'Reading this file again uses the local reader when it recognizes the statement. It only overrides the whole-file duplicate check; per-transaction duplicates are still skipped. Nothing has been sent yet.'
            : 'Extracting again is a new paid request to the AI service. It only overrides the whole-file duplicate check; per-transaction duplicates are still skipped. Nothing has been sent yet.'}
        </p>
        <button
          type="button"
          onClick={onExtractAgain}
          disabled={disabled}
          className="btn btn-sm mt-1.5"
        >
          Extract again
        </button>
      </details>
    </div>
  )
}

export function MatchesEarlierImport({ prior }: { prior: PriorImport }) {
  return (
    <div role="status" className="note note-warn">
      This file was already imported
      {prior.imported_at && <> · <TimeAgo when={prior.imported_at} /></>}
      {prior.file_name && ` · “${prior.file_name}”`}.
      Existing transactions are skipped, so importing again won’t create duplicates.
    </div>
  )
}
