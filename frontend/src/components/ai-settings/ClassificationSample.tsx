import { useState } from 'react'
import { testCategorizationSample } from '../../api/aiSettings'
import type { AIClassificationSample, GlobalAIUseCase } from '../../types/aiSettings'
import { effortLabel, errorMessage } from './labels'

// Sends one made-up expense to the saved categorization model.
export function ClassificationSample({ saved }: { saved: GlobalAIUseCase | undefined }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [result, setResult] = useState<AIClassificationSample | null>(null)

  const run = async () => {
    setBusy(true)
    setError(null)
    setResult(null)
    try {
      setResult(await testCategorizationSample())
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section aria-labelledby="ai-classification-sample-heading" className="rounded-md border border-gray-200 bg-gray-50 p-4 text-sm">
      <h3 id="ai-classification-sample-heading" className="text-sm font-semibold text-gray-900">Test classification</h3>
      <p className="mt-1 text-xs text-gray-600">
        {saved?.enabled
          ? `Sends one made-up expense, “Example Coffee”, to ${saved.connection_name} · ${saved.model || 'Model default'} · ${effortLabel(saved.effort)}. The provider bills it as one small request. Your ledger is not read or changed.`
          : 'Turn on Categorization first.'}
      </p>
      <button
        type="button"
        disabled={!saved?.enabled || busy}
        onClick={() => void run()}
        className="mt-3 rounded-md border border-indigo-300 bg-surface px-3 py-1.5 font-medium text-indigo-700 hover:bg-indigo-50 disabled:opacity-50"
      >
        {busy ? 'Testing…' : 'Test classification'}
      </button>
      {error && <p role="alert" className="mt-3 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-xs text-red-700">{error}</p>}
      {result && (
        <div aria-live="polite" className="mt-3 rounded-md border border-emerald-200 bg-emerald-50 px-3 py-2 text-xs text-emerald-900">
          <p className="font-medium">It answered {result.category_name}, {Math.round(result.confidence * 100)}% sure</p>
          {result.reason && <p>{result.reason}</p>}
        </div>
      )}
    </section>
  )
}
