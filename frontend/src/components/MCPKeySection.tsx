import { useEffect, useState } from 'react'
import { getMCPKeyStatus, issueMCPKey, mcpEndpoint, revokeMCPKey } from '../api/mcpKey'

const button = 'rounded border border-gray-300 bg-surface px-3 py-2 text-sm font-medium hover:bg-gray-50 disabled:opacity-50'

function NewKey({ value, onDone }: { value: string; onDone: () => void }) {
  const [visible, setVisible] = useState(false)

  return <div className="space-y-2 rounded bg-gray-50 p-3 text-sm">
    <label className="block">New key
      <input type={visible ? 'text' : 'password'} autoComplete="off" spellCheck={false} readOnly value={value}
        onFocus={(e) => e.target.select()} className="mt-1 w-full rounded border border-gray-300 px-2 py-1 font-mono" />
    </label>
    <p>This is the only time you can copy this key.</p>
    <div className="flex flex-wrap gap-2">
      <button type="button" className={button} onClick={() => setVisible(!visible)}>{visible ? 'Hide key' : 'Show key'}</button>
      <button type="button" className={button} onClick={onDone}>Done</button>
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

  return <section aria-labelledby="mcp-heading" className="space-y-3">
    <h2 id="mcp-heading" className="text-lg font-semibold text-gray-900">AI assistant access (MCP)</h2>
    <div className="space-y-3 rounded-lg border border-gray-200 bg-surface p-4">
      <p className="text-sm text-gray-600">An assistant with this key can read and change your records. Each change can be undone.</p>
      {active !== null && <>
        <p aria-live="polite" className="text-sm">{active ? 'Key active.' : 'No active key.'}</p>
        {active && <p className="text-sm">
          Endpoint: <code className="break-all">{mcpEndpoint()}</code>.
          {' '}Set the HTTP header <code>Authorization: Bearer &lt;key&gt;</code> in your MCP client.
        </p>}
        <div className="flex flex-wrap gap-2">
          <button type="button" className={button} disabled={busy} onClick={() => void change('issue')}>{active ? 'Replace key' : 'Create key'}</button>
          {active && <button type="button" className={button} disabled={busy} onClick={() => void change('revoke')}>Revoke key</button>}
        </div>
        {key && <NewKey value={key} onDone={() => setKey('')} />}
      </>}
      {active === null && !error && <p aria-live="polite">Checking access…</p>}
      {error && <div role="alert" className="text-sm text-red-700">{error} <button type="button" className={button} onClick={() => { setError(''); setAttempt(attempt + 1) }}>Check again</button></div>}
    </div>
  </section>
}
