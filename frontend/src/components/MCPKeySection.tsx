import { useEffect, useState } from 'react'
import { getMCPKeyStatus, issueMCPKey, mcpEndpoint, revokeMCPKey } from '../api/mcpKey'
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

export function MCPKeySection() {
  const [active, setActive] = useState<boolean | null>(null)
  const [key, setKey] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let current = true
    getMCPKeyStatus()
      .then((next) => { if (current) setActive(next) })
      .catch(() => { if (current) setError('Could not check the current key.') })
    return () => { current = false }
  }, [attempt])

  async function change(action: 'issue' | 'revoke') {
    setBusy(true)
    setError('')
    setKey('')
    try {
      if (action === 'issue') {
        setKey(await issueMCPKey())
        setActive(true)
      } else {
        await revokeMCPKey()
        setActive(false)
      }
    } catch {
      setActive(null)
      setError('Could not confirm the change. Check the current key before trying again.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <SettingsCard title="AI assistant access (MCP)" sub="An assistant with this key can read and change your records. Each change can be undone.">
      {active !== null && (
        <>
          <p aria-live="polite" className={active ? 'font-medium text-gain' : 'text-sub'}>{active ? 'Key active.' : 'No active key.'}</p>
          {active && (
            <p className="mt-1">
              Endpoint: <code className="break-all">{mcpEndpoint()}</code>.
              {' '}Set the HTTP header <code>Authorization: Bearer &lt;key&gt;</code> in your MCP client.
            </p>
          )}
          <div className="mt-4 flex flex-wrap gap-2">
            <button type="button" className={active ? 'btn' : 'btn btn-primary'} disabled={busy} onClick={() => void change('issue')}>{active ? 'Replace key' : 'Create key'}</button>
            {active && <button type="button" className="btn btn-ghost btn-quiet-danger" disabled={busy} onClick={() => void change('revoke')}>Revoke key</button>}
          </div>
          {key && <NewKey value={key} onDone={() => setKey('')} />}
        </>
      )}
      {active === null && !error && <p aria-live="polite" className="text-soft">Checking access…</p>}
      {error && (
        <div role="alert" className="note note-error flex flex-wrap items-center justify-between gap-2">
          {error}
          <button type="button" className="btn btn-sm" onClick={() => { setError(''); setAttempt(attempt + 1) }}>Check again</button>
        </div>
      )}
    </SettingsCard>
  )
}
