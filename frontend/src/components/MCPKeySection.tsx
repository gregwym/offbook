import { useEffect, useState } from 'react'
import { getMCPDebugKeyStatus, getMCPKeyScope, issueMCPDebugKey, issueMCPKey, mcpEndpoint, revokeMCPDebugKey, revokeMCPKey } from '../api/mcpKey'
import { useScopeStore } from '../store/scopeStore'
import type { Scope } from '../types/scope'

const button = 'rounded border border-gray-300 bg-white px-3 py-2 text-sm font-medium hover:bg-gray-50 disabled:opacity-50'
const bookName = { personal: 'Personal', household: 'Household' }

function MCPConnection() {
  return <p className="text-sm">
    Streamable HTTP endpoint: <code className="break-all">{mcpEndpoint()}</code>.
    {' '}Set the HTTP header <code>Authorization: Bearer &lt;key&gt;</code> in your MCP client.
  </p>
}

function NewKey({ label, value, onDone }: { label: string; value: string; onDone: () => void }) {
  const [visible, setVisible] = useState(false)

  return <div className="space-y-2 rounded bg-gray-50 p-3 text-sm">
    <label className="block">{label}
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
  const books = useScopeStore((s) => s.available)
  const [selected, setSelected] = useState<Scope>('personal')
  const [active, setActive] = useState<Scope | '' | null>(null)
  const [key, setKey] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let current = true
    getMCPKeyScope().then((scope) => {
      if (current) {
        setActive(scope)
        if (scope) setSelected(scope)
      }
    }).catch(() => { if (current) setError('Could not check the current read key.') })
    return () => { current = false }
  }, [attempt])

  async function change(action: 'issue' | 'revoke') {
    setBusy(true)
    setError('')
    setKey('')
    try {
      if (action === 'revoke') {
        await revokeMCPKey()
        setActive('')
      } else {
        const issued = await issueMCPKey(selected)
        setActive(issued.scope)
        setKey(issued.key)
      }
    } catch {
      setError('Could not confirm the change. Check the current key before trying again.')
      setActive(null)
    } finally {
      setBusy(false)
    }
  }

  return (
    <section aria-labelledby="mcp-heading" className="space-y-3">
      <h2 id="mcp-heading" className="text-lg font-semibold text-gray-900">MCP report access</h2>
      <div className="space-y-3 rounded-lg border border-gray-200 bg-white p-4">
        <p className="text-sm text-gray-600">Connect an MCP client to read reports from one book. A household key reads shared totals.</p>
        {active !== null && (
          <>
            <p aria-live="polite" className="text-sm">{active ? `Active read key: ${bookName[active]} book.` : 'No active read key.'}</p>
            <label className="flex flex-wrap items-center gap-2 text-sm">Book for the new key
              <select className="rounded border border-gray-300 px-2 py-1" value={books.includes(selected) ? selected : ''} disabled={busy} onChange={(e) => {
                const book = e.target.value
                if (book === 'personal' || book === 'household') setSelected(book)
              }}>
                {!books.includes(selected) && <option value="" disabled>Select a book</option>}
                {books.map((book) => <option key={book} value={book}>{bookName[book]}</option>)}
              </select>
            </label>
            {active && <MCPConnection />}
            {active && <p className="text-sm text-gray-600">Replacing or revoking the key immediately stops access with the old key.</p>}
            <div className="flex flex-wrap gap-2">
              <button type="button" className={button} disabled={busy || !books.includes(selected)} onClick={() => void change('issue')}>{active ? 'Replace read key' : 'Create read key'}</button>
              {active && <button type="button" className={button} disabled={busy} onClick={() => void change('revoke')}>Revoke read key</button>}
            </div>
            {key && <NewKey label="New read key" value={key} onDone={() => setKey('')} />}
          </>
        )}
        {active === null && !error && <p aria-live="polite">Checking read access…</p>}
        {error && <div role="alert" className="text-sm text-red-700">{error} <button type="button" className={button} onClick={() => { setError(''); setAttempt(attempt + 1) }}>Check again</button></div>}
      </div>
    </section>
  )
}

export function MCPDebugKeySection() {
  const [active, setActive] = useState<boolean | null>(null)
  const [key, setKey] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let current = true
    getMCPDebugKeyStatus().then((next) => {
      if (current) setActive(next)
    }).catch(() => {
      if (current) setError('Could not check the current debug key.')
    })
    return () => { current = false }
  }, [attempt])

  async function change(action: 'issue' | 'revoke') {
    setBusy(true)
    setError('')
    setKey('')
    try {
      if (action === 'issue') {
        setKey(await issueMCPDebugKey())
        setActive(true)
      } else {
        await revokeMCPDebugKey()
        setActive(false)
      }
    } catch {
      setActive(null)
      setError('Could not confirm the change. Check the current key before trying again.')
    } finally {
      setBusy(false)
    }
  }

  return <section aria-labelledby="mcp-debug-heading" className="space-y-3">
    <h2 id="mcp-debug-heading" className="text-lg font-semibold text-gray-900">MCP debug access</h2>
    <div className="space-y-3 rounded-lg border border-gray-200 bg-white p-4">
      <p className="text-sm text-gray-600">
        A debug key lets an MCP client you trust read financial records from your Offbook account for troubleshooting.
        It stays active until you replace or revoke it here.
      </p>
      {active !== null && <>
        <p aria-live="polite" className="text-sm">{active ? 'Debug key active.' : 'No active debug key.'}</p>
        {active && <MCPConnection />}
        <div className="flex flex-wrap gap-2">
          <button type="button" className={button} disabled={busy} onClick={() => void change('issue')}>
            {active ? 'Replace debug key' : 'Create debug key'}
          </button>
          {active && <button type="button" className={button} disabled={busy} onClick={() => void change('revoke')}>Revoke debug key</button>}
        </div>
        {key && <NewKey label="New debug key" value={key} onDone={() => setKey('')} />}
      </>}
      {active === null && !error && <p aria-live="polite">Checking debug access…</p>}
      {error && <div role="alert" className="text-sm text-red-700">{error} <button type="button" className={button} onClick={() => { setError(''); setAttempt(attempt + 1) }}>Check again</button></div>}
    </div>
  </section>
}
