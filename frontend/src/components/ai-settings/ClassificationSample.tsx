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
    <section aria-labelledby="ai-classification-sample-heading" className="note">
      <h3 id="ai-classification-sample-heading" className="text-sm font-semibold text-ink">Test classification</h3>
      <p className="mt-1 text-xs text-sub">
        {saved?.enabled
          ? `Sends one made-up expense, “Example Coffee”, to ${saved.connection_name} · ${saved.model || 'Model default'} · ${effortLabel(saved.effort)}. The provider bills it as one small request. Your ledger is not read or changed.`
          : 'Turn on Categorization first.'}
      </p>
      <button
        type="button"
        disabled={!saved?.enabled || busy}
        onClick={() => void run()}
        className="btn btn-tint mt-3"
      >
        {busy ? 'Testing…' : 'Test classification'}
      </button>
      {error && <p role="alert" className="note note-error mt-3">{error}</p>}
      {result && (
        <div aria-live="polite" className="note note-ok mt-3">
          <p className="font-medium">It answered {result.category_name}, {Math.round(result.confidence * 100)}% sure</p>
          {result.reason && <p>{result.reason}</p>}
        </div>
      )}
    </section>
  )
}
