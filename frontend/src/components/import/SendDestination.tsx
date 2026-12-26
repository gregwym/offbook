import { Link } from 'react-router-dom'
import type { GlobalAISettings, GlobalAIUseCase } from '../../types/aiSettings'
import { documentScopeSentence, isNativePdfTarget, isPhoto } from './importFile'

// SendDestination says where the chosen document will go before it is sent.
export function SendDestination({ file, accountName, settings, target, loading, error, unread, onLeave }: {
  file: File
  accountName?: string
  settings: GlobalAISettings | null
  target?: GlobalAIUseCase
  loading: boolean
  error: string | null
  // Offbook already tried to read this file on its own.
  unread: boolean
  onLeave: () => void
}) {
  if (loading) {
    return <p className="note">Checking the statement extraction destination…</p>
  }
  if (error) {
    return <div role="alert" className="note note-error">{error}</div>
  }
  if (!target) {
    return (
      <div role="status" className="note note-warn">
        <p className="font-medium">AI statement extraction is not configured</p>
        <p className="mt-0.5">
          {settings?.can_manage
            ? 'Add a connection and choose it for Statement extraction in Settings. CSV import still works.'
            : 'Ask an instance administrator to configure Statement extraction. CSV import still works and you never need to provide a key.'}
        </p>
        {settings?.can_manage && <Link to="/settings/ai" onClick={onLeave} className="mt-1 inline-block font-medium underline">Open AI settings</Link>}
      </div>
    )
  }
  return (
    <section aria-label="Destination and document scope" className="note note-info space-y-2">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <p className="font-medium">Send to this destination</p>
          <p className="text-accent">{accountName ?? 'Selected account'} · “{file.name}” · {Math.max(1, Math.round(file.size / 1024))} KB</p>
        </div>
        <span className="rounded border border-accent/35 bg-surface/70 px-2 py-0.5 text-xs">
          PDF or photo · {isNativePdfTarget(file, target) ? 'original PDF' : isPhoto(file) ? 'original photo' : 'page images + readable text'}
        </span>
      </div>
      <dl className="grid gap-x-4 gap-y-1 text-xs sm:grid-cols-2">
        <div><dt className="inline text-accent">Connection: </dt><dd className="inline">{target.connection_name || 'Configured connection'}</dd></div>
        <div><dt className="inline text-accent">Real host: </dt><dd className="inline font-mono">{target.host}</dd></div>
        <div><dt className="inline text-accent">Model: </dt><dd className="inline">{target.model || 'Model default'}</dd></div>
        <div><dt className="inline text-accent">Reasoning effort: </dt><dd className="inline">{target.effort === 'none' ? 'None' : target.effort ?? 'Model default'}</dd></div>
      </dl>
      <p className="text-accent">{documentScopeSentence(file, target)}</p>
      <p className="text-xs text-accent">Selecting a file or opening Settings sends nothing. A long statement goes to this destination in several requests, and never to another one.{!isPhoto(file) && !unread && ' An equity plan statement is read here first; if that fails, you are asked before it is sent.'}</p>
    </section>
  )
}
