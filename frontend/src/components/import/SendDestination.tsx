import { Link } from 'react-router-dom'
import type { GlobalAISettings, GlobalAIUseCase } from '../../types/aiSettings'
import { documentScopeSentence, isNativePdfTarget, isPhoto } from './importFile'

// SendDestination says where the chosen document will go before it is sent.
export function SendDestination({ file, accountName, settings, target, loading, error, onLeave }: {
  file: File
  accountName?: string
  settings: GlobalAISettings | null
  target?: GlobalAIUseCase
  loading: boolean
  error: string | null
  onLeave: () => void
}) {
  if (loading) {
    return <p className="rounded-md border border-gray-200 bg-gray-50 px-3 py-2 text-sm text-gray-600">Checking the statement extraction destination…</p>
  }
  if (error) {
    return <div role="alert" className="rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">{error}</div>
  }
  if (!target) {
    return (
      <div role="status" className="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-950">
        <p className="font-medium">AI statement extraction is not configured</p>
        <p className="mt-0.5">
          {settings?.can_manage
            ? 'Add a connection and choose it for Statement extraction in Settings. CSV import still works.'
            : 'Ask an instance administrator to configure Statement extraction. CSV import still works and you never need to provide a key.'}
        </p>
        {settings?.can_manage && <Link to="/settings" onClick={onLeave} className="mt-1 inline-block font-medium underline">Open AI settings</Link>}
      </div>
    )
  }
  return (
    <section aria-label="Destination and document scope" className="space-y-2 rounded-md border border-indigo-200 bg-indigo-50 px-3 py-3 text-sm text-indigo-950">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <p className="font-medium">Send to this destination</p>
          <p className="text-indigo-900">{accountName ?? 'Selected account'} · “{file.name}” · {Math.max(1, Math.round(file.size / 1024))} KB</p>
        </div>
        <span className="rounded border border-indigo-300 bg-surface/70 px-2 py-0.5 text-xs">
          PDF or photo · {isNativePdfTarget(file, target) ? 'original PDF' : isPhoto(file) ? 'original photo' : 'page images + readable text'}
        </span>
      </div>
      <dl className="grid gap-x-4 gap-y-1 text-xs sm:grid-cols-2">
        <div><dt className="inline text-indigo-700">Connection: </dt><dd className="inline">{target.connection_name || 'Configured connection'}</dd></div>
        <div><dt className="inline text-indigo-700">Real host: </dt><dd className="inline font-mono">{target.host}</dd></div>
        <div><dt className="inline text-indigo-700">Model: </dt><dd className="inline">{target.model || 'Model default'}</dd></div>
        <div><dt className="inline text-indigo-700">Reasoning effort: </dt><dd className="inline">{target.effort === 'none' ? 'None' : target.effort ?? 'Model default'}</dd></div>
      </dl>
      <p className="text-indigo-900">{documentScopeSentence(file, target)}</p>
      <p className="text-xs text-indigo-800">Selecting a file or opening Settings sends nothing. Sending starts one extraction; switching providers or resending is never automatic.</p>
    </section>
  )
}
