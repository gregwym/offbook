import type { PriorImport } from '../../types/transaction'

// AlreadyImported stops before a second paid reading of the same document; the
// owner can still ask for one.
export function AlreadyImported({ prior, disabled, onShowHistory, onExtractAgain }: {
  prior: PriorImport | null
  disabled: boolean
  onShowHistory: () => void
  onExtractAgain: () => void
}) {
  return (
    <div role="alert" className="rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900">
      <p className="font-medium">You already imported this exact statement. Nothing was sent.</p>
      <p className="mt-0.5">
        {prior?.file_name ? `Previous file: “${prior.file_name}”` : 'A matching import is in this account’s history.'}
        {prior?.imported_at ? ` · imported ${new Date(prior.imported_at).toLocaleDateString()}` : ''}
      </p>
      <button
        type="button"
        onClick={onShowHistory}
        className="mt-2 rounded-md bg-indigo-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-indigo-700"
      >
        View previous import
      </button>
      <details className="mt-2 text-xs">
        <summary className="cursor-pointer font-medium">Extract again</summary>
        <p className="mt-1">
          Extracting again is a new paid request to the AI service. It only overrides the whole-file duplicate check; per-transaction duplicates are still skipped. Nothing has been sent yet.
        </p>
        <button
          type="button"
          onClick={onExtractAgain}
          disabled={disabled}
          className="mt-1.5 rounded-md border border-amber-400 bg-surface px-2.5 py-1 text-xs font-medium text-amber-900 hover:bg-amber-100 disabled:opacity-50"
        >
          Extract again
        </button>
      </details>
    </div>
  )
}

export function MatchesEarlierImport({ prior }: { prior: PriorImport }) {
  return (
    <div role="status" className="rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900">
      This file matches a statement already imported
      {prior.file_name ? ` (“${prior.file_name}”` : ''}
      {prior.imported_at ? `${prior.file_name ? ', ' : ' ('}${new Date(prior.imported_at).toLocaleDateString()}` : ''}
      {prior.file_name || prior.imported_at ? ')' : ''}. Existing transactions are
      skipped, so importing again won’t create duplicates.
    </div>
  )
}
