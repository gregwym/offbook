import type { PriorImport } from '../../types/transaction'
import { TimeAgo } from '../TimeAgo'

// AlreadyImported stops before a file is read a second time. The owner can still
// ask for that.
export function AlreadyImported({ prior, disabled, onShowHistory, onReadAgain }: {
  prior: PriorImport | null
  disabled: boolean
  onShowHistory: () => void
  onReadAgain: () => void
}) {
  return (
    <div role="alert" className="note note-warn">
      <p className="font-medium">You already imported this exact file. Nothing was sent.</p>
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
        <summary className="cursor-pointer font-medium">Read it again</summary>
        <p className="mt-1">
          Reading it again can be a new paid request to the AI service. Transactions that this account already has are still skipped. Nothing has been sent yet.
        </p>
        <button
          type="button"
          onClick={onReadAgain}
          disabled={disabled}
          className="btn btn-sm mt-1.5"
        >
          Read again
        </button>
      </details>
    </div>
  )
}
