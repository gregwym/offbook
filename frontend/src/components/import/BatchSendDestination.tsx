import { Link } from 'react-router-dom'
import type { GlobalAISettings, GlobalAIUseCase } from '../../types/aiSettings'
import { fileMode, isNativePdfTarget, isPhoto } from './importFile'

// BatchSendDestination says where the listed files go before the one click
// that sends them all.
export function BatchSendDestination({ files, accountName, settings, target, loading, error, onLeave }: {
  files: File[]
  accountName?: string
  settings: GlobalAISettings | null
  target?: GlobalAIUseCase
  loading: boolean
  error: string | null
  onLeave: () => void
}) {
  const aiFiles = files.filter((f) => fileMode(f) === 'ai')
  if (loading) {
    return <p className="note">Checking the statement extraction destination…</p>
  }
  if (error) {
    return <div role="alert" className="note note-error">{error}</div>
  }
  if (aiFiles.length === 0) {
    return (
      <section aria-label="Destination and document scope" className="note note-info space-y-1.5">
        <p className="font-medium">Read on the Offbook server</p>
        <p className="text-accent">{accountName ?? 'Selected account'} · {files.length} CSV files</p>
        <p className="text-xs text-accent">CSV files are read on the Offbook server without AI. Nothing is posted to your ledger until you import.</p>
      </section>
    )
  }
  if (!target) {
    return (
      <div role="status" className="note note-warn">
        <p className="font-medium">No AI is connected to read {aiFiles.length === 1 ? 'this file' : 'these files'}</p>
        <p className="mt-0.5">
          {settings?.can_manage
            ? 'Connect one for Statement extraction in Settings first, or import a CSV file.'
            : 'Ask an administrator to connect one in Settings first, or import a CSV file. You never need to provide a key.'}
        </p>
        {settings?.can_manage && <Link to="/settings/ai" onClick={onLeave} className="mt-1 inline-block font-medium underline">Open AI settings</Link>}
      </div>
    )
  }
  const scope = aiFiles.every((f) => isNativePdfTarget(f, target))
    ? `The entire original PDFs will be sent to ${target.host}. They may contain names, addresses, account numbers, transactions and hidden metadata.`
    : aiFiles.every(isPhoto)
      ? `The entire original photos will be sent to ${target.host}. They may contain names, addresses, account numbers and transactions.`
      : `The listed PDFs and photos will be sent to ${target.host}. They may contain names, addresses, account numbers and transactions.`
  const csv = files.length > aiFiles.length ? ' CSV files in the list are read on the Offbook server and are not sent to AI.' : ''
  return (
    <section aria-label="Destination and document scope" className="note note-info space-y-2">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <p className="font-medium">Send to this destination</p>
          <p className="text-accent">{accountName ?? 'Selected account'} · {files.length} files</p>
        </div>
        <span className="rounded border border-accent/35 bg-surface/70 px-2 py-0.5 text-xs">
          {aiFiles.every((f) => isNativePdfTarget(f, target)) ? 'original PDFs' : 'documents'}
        </span>
      </div>
      <dl className="grid gap-x-4 gap-y-1 text-xs sm:grid-cols-2">
        <div><dt className="inline text-accent">Connection: </dt><dd className="inline">{target.connection_name || 'Configured connection'}</dd></div>
        <div><dt className="inline text-accent">Real host: </dt><dd className="inline font-mono">{target.host}</dd></div>
        <div><dt className="inline text-accent">Model: </dt><dd className="inline">{target.model || 'Model default'}</dd></div>
        <div><dt className="inline text-accent">Reasoning effort: </dt><dd className="inline">{target.effort === 'none' ? 'None' : target.effort ?? 'Model default'}</dd></div>
      </dl>
      <p className="text-accent">{scope}{csv} Nothing is posted to your ledger yet.</p>
      <p className="text-xs text-accent">One click sends every file listed above to this destination. A long statement goes in several requests, and never to another one.</p>
    </section>
  )
}
