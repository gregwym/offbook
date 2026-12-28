import { useEffect, useState, type FormEvent } from 'react'
import { createMCPKey, listMCPKeys, mcpEndpoint, revokeMCPKey, type MCPKey } from '../api/mcpKey'
import { SettingsCard } from './settings/SettingsCard'

function NewKey({ value, onDone }: { value: string; onDone: () => void }) {
  const [visible, setVisible] = useState(false)

  return <div className="inset mt-4 space-y-2.5">
    <label className="block font-medium text-ink">New key
      <input type={visible ? 'text' : 'password'} autoComplete="off" spellCheck={false} readOnly value={value}
        onFocus={(e) => e.target.select()} className="input input-sm mt-1 w-full bg-surface font-mono" />
    </label>
    <p>This is the only time you can copy this key.</p>
    <div className="flex flex-wrap gap-2">
      <button type="button" className="btn" onClick={() => setVisible(!visible)}>{visible ? 'Hide key' : 'Show key'}</button>
      <button type="button" className="btn" onClick={onDone}>Done</button>
    </div>
  </div>
}

function Times({ created_at, last_used_at }: MCPKey) {
  const at = (value: string) => new Date(value).toLocaleString()
  // Uses of a key from before the upgrade were not recorded, so it cannot be
  // called unused.
  const used = last_used_at ? `Last used ${at(last_used_at)}` : created_at ? 'Never used' : 'Last used: unknown'
  return <p className="text-xs text-sub">{created_at ? `Created ${at(created_at)}` : 'Created: unknown'} · {used}</p>
}

export function MCPKeySection() {
  const [keys, setKeys] = useState<MCPKey[] | null>(null)
  const [name, setName] = useState('')
  const [created, setCreated] = useState<{ id: number; key: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let current = true
    listMCPKeys()
      .then((next) => { if (current) setKeys(next) })
      .catch(() => { if (current) setError('Could not check your keys.') })
    return () => { current = false }
  }, [attempt])

  async function change(action: () => Promise<void>) {
    setBusy(true)
    setError('')
    try {
      await action()
    } catch {
      setKeys(null)
      setError('Could not confirm the change. Check your keys before trying again.')
    } finally {
      setBusy(false)
    }
  }

  function create(event: FormEvent) {
    event.preventDefault()
    void change(async () => {
      setCreated(null)
      const { key, ...item } = await createMCPKey(name)
      setCreated({ id: item.id, key })
      setKeys((now) => now && [...now, item])
      setName('')
    })
  }

  function revoke(id: number) {
    void change(async () => {
      await revokeMCPKey(id)
      setCreated((shown) => shown?.id === id ? null : shown)
      setKeys((now) => now && now.filter((k) => k.id !== id))
    })
  }

  return (
    <SettingsCard title="AI assistant access (MCP)" sub="An assistant with a key can read and change your records. Each change can be undone. Give each assistant its own key, so you can revoke one without disconnecting the others.">
      {keys !== null && (
        <>
          <form className="flex flex-wrap items-end gap-2" onSubmit={create}>
            <label className="min-w-0 flex-1 basis-48 font-medium text-ink">Name
              <input className="input input-sm mt-1 w-full" value={name} autoComplete="off" onChange={(e) => setName(e.target.value)} />
            </label>
            <button type="submit" className={keys.length ? 'btn' : 'btn btn-primary'} disabled={busy}>Create key</button>
          </form>
          {created && <NewKey key={created.id} value={created.key} onDone={() => setCreated(null)} />}
          {keys.length === 0
            ? <p aria-live="polite" className="mt-4 text-sub">No keys yet.</p>
            : (
              <>
                <p className="mt-4">
                  Endpoint: <code className="break-all">{mcpEndpoint()}</code>.
                  {' '}Set the HTTP header <code>Authorization: Bearer &lt;key&gt;</code> in your MCP client.
                </p>
                <ul className="mt-2 divide-y divide-line">
                  {keys.map((k) => (
                    <li key={k.id} className="flex items-center justify-between gap-3 py-2.5">
                      <div className="min-w-0">
                        <p className="flex flex-wrap items-center gap-x-2">
                          <span className="min-w-0 font-medium text-ink wrap-anywhere">{k.name}</span>
                          <span className="badge">MCP</span>
                        </p>
                        <Times {...k} />
                      </div>
                      <button type="button" className="btn btn-sm btn-ghost btn-quiet-danger shrink-0" aria-label={`Revoke ${k.name}`} disabled={busy} onClick={() => revoke(k.id)}>Revoke</button>
                    </li>
                  ))}
                </ul>
              </>
            )}
        </>
      )}
      {keys === null && !error && <p aria-live="polite" className="text-soft">Checking access…</p>}
      {error && (
        <div role="alert" className="note note-error flex flex-wrap items-center justify-between gap-2">
          {error}
          <button type="button" className="btn btn-sm" onClick={() => { setError(''); setAttempt(attempt + 1) }}>Check again</button>
        </div>
      )}
    </SettingsCard>
  )
}
