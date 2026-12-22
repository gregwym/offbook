import { useState, type FormEvent } from 'react'
import { Pencil, Plus, Trash2, X } from 'lucide-react'
import { createAIConnection, deleteAIConnection, updateAIConnection } from '../../api/aiSettings'
import type { AIProtocol, GlobalAIConnection } from '../../types/aiSettings'
import { Field } from './Field'
import { PROTOCOLS, PROTOCOL_ENDPOINTS, PROTOCOL_LABELS, connectionLabel, inputClass, primaryClass, secondaryClass, labelsOf } from './labels'

// run saves one change, reloads the settings and shows the message; it returns
// false when the save failed.
export type RunSave = (save: () => Promise<unknown>, done: string) => Promise<boolean>

export function ConnectionsPanel({ connections, busy, run, onChanged }: {
  connections: GlobalAIConnection[]
  busy: boolean
  run: RunSave
  onChanged: (id: number) => void
}) {
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<number | null>(null)

  return (
    <section aria-labelledby="ai-connections-heading">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 id="ai-connections-heading" className="text-sm font-semibold text-gray-900">Connections</h3>
          <p className="text-xs text-gray-600">Add a provider once, then choose it for any use case below.</p>
        </div>
        <button
          type="button"
          onClick={() => setAdding((v) => !v)}
          className="inline-flex items-center gap-1 rounded-md border border-indigo-300 px-2.5 py-1.5 text-sm font-medium text-indigo-700 hover:bg-indigo-50"
        >
          {adding ? <X size={14} /> : <Plus size={14} />} {adding ? 'Cancel' : 'Add connection'}
        </button>
      </div>

      {adding && <NewConnection busy={busy} run={run} onAdded={() => setAdding(false)} />}

      {connections.length === 0 ? (
        <p className="mt-3 text-sm text-gray-500">No connections yet. AI features stay off until you add one and choose it below.</p>
      ) : (
        <ul className="mt-3 divide-y divide-gray-100 rounded-md border border-gray-200">
          {connections.map((conn) => (
            <li key={conn.id} className="px-3 py-2 text-sm">
              {editing === conn.id ? (
                <EditConnection conn={conn} busy={busy} run={run} onClose={(saved) => {
                  setEditing(null)
                  if (saved) onChanged(conn.id)
                }} />
              ) : (
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="min-w-0">
                    <p className="font-medium text-gray-900 break-all">{connectionLabel(conn, connections)}</p>
                    <p className="text-xs text-gray-600">
                      {PROTOCOL_LABELS[conn.protocol]} · {conn.host} · {conn.protocol === 'ollama' ? 'No key needed' : conn.key_set ? 'Key configured' : 'No key'}
                    </p>
                    <p className="mt-0.5 text-xs text-gray-600">Used by: {labelsOf(conn.used_by) || 'No use case'}</p>
                  </div>
                  <div className="flex gap-1.5">
                    <button type="button" onClick={() => setEditing(conn.id)} className="inline-flex items-center gap-1 rounded border border-gray-300 px-2 py-1 text-xs text-gray-700">
                      <Pencil size={12} /> Edit
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => {
                        if (window.confirm(`Delete the connection “${conn.name}”?`)) void run(() => deleteAIConnection(conn.id), 'Connection deleted.')
                      }}
                      className="inline-flex items-center gap-1 rounded border border-gray-300 px-2 py-1 text-xs text-red-700 disabled:opacity-50"
                    >
                      <Trash2 size={12} /> Delete
                    </button>
                  </div>
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function NewConnection({ busy, run, onAdded }: { busy: boolean; run: RunSave; onAdded: () => void }) {
  const [name, setName] = useState('')
  const [protocol, setProtocol] = useState<AIProtocol>('openai')
  const [endpoint, setEndpoint] = useState('')
  const [key, setKey] = useState('')

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const input = { name, protocol, endpoint, api_key: protocol === 'ollama' ? '' : key }
    if (await run(() => createAIConnection(input), 'Connection added. Choose it in a use case below.')) onAdded()
  }

  return (
    <form onSubmit={(e) => void submit(e)} className="mt-3 space-y-3 rounded-md border border-gray-200 bg-gray-50 p-3">
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Name">
          <input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} maxLength={120} placeholder="e.g. OpenAI" />
        </Field>
        <Field label="Protocol">
          <select
            className={inputClass}
            value={protocol}
            onChange={(e) => {
              setProtocol(e.target.value as AIProtocol)
              setEndpoint('')
              setKey('')
            }}
          >
            {PROTOCOLS.map((p) => <option key={p} value={p}>{PROTOCOL_LABELS[p]}</option>)}
          </select>
        </Field>
      </div>
      <Field label="Address" hint={`Leave blank for ${PROTOCOL_ENDPOINTS[protocol]}.`}>
        <input className={inputClass} value={endpoint} onChange={(e) => setEndpoint(e.target.value)} placeholder={PROTOCOL_ENDPOINTS[protocol]} />
      </Field>
      {protocol !== 'ollama' && (
        <Field label="API key" hint={`${protocol === 'openai' ? 'Leave blank for a service that needs no key. ' : ''}Saved encrypted and never shown again.`}>
          <input type="password" autoComplete="new-password" className={inputClass} value={key} onChange={(e) => setKey(e.target.value)} placeholder="Paste key" />
        </Field>
      )}
      <button type="submit" disabled={busy || !name.trim()} className={primaryClass}>{busy ? 'Saving…' : 'Save connection'}</button>
    </form>
  )
}

function EditConnection({ conn, busy, run, onClose }: {
  conn: GlobalAIConnection
  busy: boolean
  run: RunSave
  onClose: (saved: boolean) => void
}) {
  const [name, setName] = useState(conn.name)
  const [key, setKey] = useState('')
  const affected = labelsOf(conn.used_by)

  const save = async () => {
    if (await run(() => updateAIConnection(conn.id, { name, ...(key.trim() ? { api_key: key } : {}) }), 'Connection saved.')) onClose(true)
  }

  return (
    <div className="space-y-2">
      <Field label="Name">
        <input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} maxLength={120} />
      </Field>
      <Field label="Replace API key" hint="Leave blank to keep the saved key. To use another address, add a new connection.">
        <input type="password" autoComplete="new-password" className={inputClass} value={key} onChange={(e) => setKey(e.target.value)} placeholder={conn.key_set ? 'Saved key is hidden' : 'No key saved'} />
      </Field>
      {key.trim() && affected && <p className="text-xs text-amber-900">Replacing this key affects: {affected}.</p>}
      <div className="flex flex-wrap gap-2">
        <button type="button" disabled={busy || !name.trim()} onClick={() => void save()} className={primaryClass}>{busy ? 'Saving…' : 'Save changes'}</button>
        <button type="button" disabled={busy} onClick={() => onClose(false)} className={secondaryClass}>Cancel</button>
      </div>
    </div>
  )
}
