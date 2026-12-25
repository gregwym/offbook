import { useState, type FormEvent } from 'react'
import { Trash2 } from 'lucide-react'
import { createAIConnection, deleteAIConnection, updateAIConnection } from '../../api/aiSettings'
import type { AIProtocol, GlobalAIConnection } from '../../types/aiSettings'
import { ConfirmDialog } from '../ConfirmDialog'
import { ModalShell } from '../ModalShell'
import { inputClass } from '../fieldStyles'
import { Field } from './Field'
import { PROTOCOLS, PROTOCOL_ENDPOINTS, PROTOCOL_LABELS, errorMessage, labelsOf, type RunSave } from './labels'

// ConnectionDrawer adds a provider or changes one. A saved key never comes
// back, and a different address is a different connection.
export function ConnectionDrawer({ conn, run, onSaved, onClose }: {
  conn?: GlobalAIConnection
  run: RunSave
  onSaved?: () => void
  onClose: () => void
}) {
  const [name, setName] = useState(conn?.name ?? '')
  const [protocol, setProtocol] = useState<AIProtocol>(conn?.protocol ?? 'openai')
  const [endpoint, setEndpoint] = useState('')
  const [key, setKey] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [deleting, setDeleting] = useState(false)
  const affected = labelsOf(conn?.used_by)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      if (conn) {
        await run(() => updateAIConnection(conn.id, { name, ...(key.trim() ? { api_key: key } : {}) }), 'Connection saved')
      } else {
        await run(() => createAIConnection({ name, protocol, endpoint, api_key: protocol === 'ollama' ? '' : key }), 'Connection added')
      }
      onSaved?.()
      onClose()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  return (
    <>
      <ModalShell title={conn ? 'Edit connection' : 'Add connection'} sub={conn && `${PROTOCOL_LABELS[conn.protocol]} · ${conn.host}`} onClose={onClose} closeDisabled={busy}>
        <form className="contents" onSubmit={(e) => void submit(e)}>
          <div className="sheet-body space-y-4">
            <Field label="Name">
              <input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} maxLength={120} placeholder="e.g. OpenAI" />
            </Field>
            {!conn && (
              <>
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
                <Field label="Address" hint={`Leave blank for ${PROTOCOL_ENDPOINTS[protocol]}.`}>
                  <input className={inputClass} value={endpoint} onChange={(e) => setEndpoint(e.target.value)} placeholder={PROTOCOL_ENDPOINTS[protocol]} />
                </Field>
              </>
            )}
            {conn ? (
              <Field label="Replace API key" hint="Leave blank to keep the saved key. To use another address, add a new connection.">
                <input type="password" autoComplete="new-password" className={inputClass} value={key} onChange={(e) => setKey(e.target.value)} placeholder={conn.key_set ? 'Saved key is hidden' : 'No key saved'} />
              </Field>
            ) : protocol !== 'ollama' && (
              <Field label="API key" hint={`${protocol === 'openai' ? 'Leave blank for a service that needs no key. ' : ''}Saved encrypted and never shown again.`}>
                <input type="password" autoComplete="new-password" className={inputClass} value={key} onChange={(e) => setKey(e.target.value)} placeholder="Paste key" />
              </Field>
            )}
            {conn && key.trim() && affected && <p className="note note-warn">Replacing this key affects: {affected}.</p>}
            {error && <p role="alert" className="note note-error">{error}</p>}
            {conn && (
              <button type="button" onClick={() => setDeleting(true)} disabled={busy} className="btn btn-ghost btn-quiet-danger -ml-2">
                <Trash2 size={16} /> Delete connection
              </button>
            )}
          </div>
          <div className="sheet-foot">
            <button type="button" onClick={onClose} disabled={busy} className="btn">Cancel</button>
            <button type="submit" disabled={busy || !name.trim()} className="btn btn-primary">{busy ? 'Saving…' : conn ? 'Save changes' : 'Save connection'}</button>
          </div>
        </form>
      </ModalShell>
      {deleting && conn && (
        <ConfirmDialog
          title="Delete this connection?"
          sub={conn.name}
          onConfirm={async () => {
            await run(() => deleteAIConnection(conn.id), 'Connection deleted')
            onClose()
          }}
          onClose={() => setDeleting(false)}
        >
          {affected ? `${affected} uses it. Choose another connection there first.` : 'Its saved key goes away.'}
        </ConfirmDialog>
      )}
    </>
  )
}
