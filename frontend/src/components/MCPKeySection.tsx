import { useEffect, useState, type FormEvent } from 'react'
import {
  createMCPKey, DEBUG_SCOPE, listMCPKeys, mcpEndpoint, MCP_CATEGORIES, orderedScopes, revokeMCPKey, scopeKey, scopeSummary,
  updateMCPKey, type MCPBook, type MCPKey, type MCPKeyAccess,
} from '../api/mcpKey'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'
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

type Level = 'limited' | 'full' | 'debug'
type Draft = { level: Level; scopes: Set<string> }

const defaultDraft = (): Draft => ({ level: 'limited', scopes: new Set([scopeKey('personal', 'totals')]) })
const draftFromKey = (key: MCPKey): Draft => {
  const scopes = key.scopes ?? []
  if (scopes.length === 0) return { level: 'full', scopes: new Set() }
  return scopes.includes(DEBUG_SCOPE) ? { level: 'debug', scopes: new Set() } : { level: 'limited', scopes: new Set(scopes) }
}
const accessFromDraft = (draft: Draft): MCPKeyAccess => {
  if (draft.level === 'full') return { full_access: true }
  return { full_access: false, scopes: draft.level === 'debug' ? [DEBUG_SCOPE] : orderedScopes(draft.scopes) }
}
const draftValid = (draft: Draft) => draft.level !== 'limited' || draft.scopes.size > 0

function ScopeTable({ inHousehold, scopes, onToggle, idPrefix }: {
  inHousehold: boolean
  scopes: Set<string>
  onToggle: (key: string, checked: boolean) => void
  idPrefix: string
}) {
  const columns: Array<{ book: MCPBook; label: string }> = inHousehold
    ? [{ book: 'personal', label: 'Mine' }, { book: 'household', label: 'Household' }]
    : [{ book: 'personal', label: 'Mine' }]
  return (
    <table className="w-full table-fixed border-collapse text-left">
      <caption className="sr-only">Data this key can read</caption>
      <thead>
        <tr className="text-xs text-sub">
          <th scope="col" className="py-1.5 pl-2.5 pr-2 font-medium"><span className="sr-only">Category</span></th>
          {columns.map((col) => (
            <th key={col.book} scope="col" className={`py-1.5 text-center font-medium ${col.book === 'household' ? 'w-16' : 'w-14'}`}>{col.label}</th>
          ))}
        </tr>
      </thead>
      <tbody>
        {MCP_CATEGORIES.map((category) => (
          <tr key={category.key} className="border-t border-line">
            <th scope="row" className="py-2 pl-2.5 pr-2 align-middle font-normal">
              <span className="block text-[0.8125rem] font-medium text-ink">{category.label}</span>
              <span className="block text-xs text-sub">{category.hint}</span>
            </th>
            {columns.map((col) => {
              const key = scopeKey(col.book, category.key)
              const available = col.book === 'personal' || category.household
              const inputId = `${idPrefix}-${col.book}-${category.key}`
              return (
                <td key={col.book} className="p-0 text-center align-middle">
                  {available
                    ? (
                      <label htmlFor={inputId} className="flex min-h-11 min-w-11 cursor-pointer items-center justify-center rounded-lg hover:bg-muted">
                        <input
                          id={inputId}
                          type="checkbox"
                          className="size-4 cursor-pointer"
                          aria-label={`${category.label} ${col.label}`}
                          checked={scopes.has(key)}
                          onChange={(e) => onToggle(key, e.target.checked)}
                        />
                      </label>
                    )
                    : <span className="text-sm text-sub" aria-label={`${category.label} Household not available`}>—</span>}
                </td>
              )
            })}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function AccessFields({ draft, setDraft, inHousehold, namePrefix }: {
  draft: Draft
  setDraft: (update: (draft: Draft) => Draft) => void
  inHousehold: boolean
  namePrefix: string
}) {
  const isAdmin = useAuthStore((s) => s.user?.is_admin === true)
  const levels: Array<{ key: Level; label: string; about: string }> = [
    { key: 'limited', label: 'Limited', about: 'Read-only, limited to the books and data types you check below.' },
    { key: 'full', label: 'Full access', about: 'Can read and change all your records, undo changes and refresh data.' },
    ...(isAdmin || draft.level === 'debug'
      ? [{ key: 'debug' as const, label: 'Debug', about: 'Can read and change everything on this Offbook, including other people’s accounts and data they have not shared. Direct database changes cannot be undone.' }]
      : []),
  ]
  const choose = (level: Level) => setDraft((d) => ({
    level, scopes: level === 'limited' && d.scopes.size === 0 ? new Set([scopeKey('personal', 'totals')]) : d.scopes,
  }))
  const toggle = (key: string, checked: boolean) => setDraft((d) => {
    const scopes = new Set(d.scopes)
    if (checked) scopes.add(key)
    else scopes.delete(key)
    return { ...d, scopes }
  })
  return (
    <div className="min-w-0 space-y-2">
      <fieldset>
        <legend className="text-[0.8125rem] font-medium text-ink">Access</legend>
        <div className="mt-1 flex flex-wrap gap-x-5 gap-y-1.5 text-[0.8125rem]">
          {levels.map((level) => (
            <label key={level.key} className="flex items-center gap-2">
              <input type="radio" name={namePrefix} checked={draft.level === level.key} onChange={() => choose(level.key)} /> {level.label}
            </label>
          ))}
        </div>
        <p className="mt-1 text-xs text-sub">
          {levels.find((level) => level.key === draft.level)?.about}
        </p>
      </fieldset>
      {draft.level === 'limited' && (
        <div className="overflow-hidden rounded-lg border border-line">
          <ScopeTable inHousehold={inHousehold} scopes={draft.scopes} onToggle={toggle} idPrefix={namePrefix} />
        </div>
      )}
    </div>
  )
}

export function MCPKeySection() {
  const inHousehold = useScopeStore((s) => s.available.includes('household') || s.householdId !== null)
  const [keys, setKeys] = useState<MCPKey[] | null>(null)
  const [name, setName] = useState('')
  const [draft, setDraft] = useState<Draft>(defaultDraft)
  const [editing, setEditing] = useState<{ id: number; draft: Draft } | null>(null)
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
    if (!draftValid(draft)) return
    void change(async () => {
      setCreated(null)
      const { key, ...item } = await createMCPKey(name, accessFromDraft(draft))
      setCreated({ id: item.id, key })
      setKeys((now) => now && [...now, item])
      setName('')
      setDraft(defaultDraft())
    })
  }

  function startEdit(key: MCPKey) {
    setEditing({ id: key.id, draft: draftFromKey(key) })
  }

  function saveEdit() {
    if (!editing || !draftValid(editing.draft)) return
    const id = editing.id
    void change(async () => {
      const updated = await updateMCPKey(id, accessFromDraft(editing.draft))
      setKeys((now) => now && now.map((k) => (k.id === id ? { ...k, ...updated } : k)))
      setEditing(null)
    })
  }

  function revoke(id: number) {
    void change(async () => {
      await revokeMCPKey(id)
      setCreated((shown) => shown?.id === id ? null : shown)
      setEditing((shown) => shown?.id === id ? null : shown)
      setKeys((now) => now && now.filter((k) => k.id !== id))
    })
  }

  return (
    <SettingsCard title="AI assistant access (MCP)" sub="An assistant with a key acts for you. Limited keys are read-only and only see the books and data types you choose; Full access keys can also change records, undo changes and refresh data. Give each assistant its own key, so you can revoke one without disconnecting the others.">
      {keys !== null && (
        <>
          {editing === null && (
            <form className="space-y-3" onSubmit={create}>
              <div className="flex flex-wrap items-end gap-2">
                <label className="min-w-0 flex-1 basis-48 font-medium text-ink">Name
                  <input className="input input-sm mt-1 w-full" value={name} autoComplete="off" onChange={(e) => setName(e.target.value)} />
                </label>
                <button type="submit" className={keys.length ? 'btn' : 'btn btn-primary'} disabled={busy || !draftValid(draft)}>Create key</button>
              </div>
              <AccessFields draft={draft} setDraft={setDraft} inHousehold={inHousehold} namePrefix="create-key-access" />
            </form>
          )}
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
                    <li key={k.id} className="py-2.5">
                      {editing?.id === k.id
                        ? (
                          <div className="min-w-0 space-y-3">
                            <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
                              <span className="min-w-0 font-medium text-ink wrap-anywhere">{k.name}</span>
                              <span className="text-xs text-sub">{scopeSummary(k.scopes)}</span>
                            </div>
                            <AccessFields
                              draft={editing.draft}
                              setDraft={(update) => setEditing((shown) => shown && shown.id === k.id ? { ...shown, draft: update(shown.draft) } : shown)}
                              inHousehold={inHousehold}
                              namePrefix={`edit-key-${k.id}-access`}
                            />
                            <div className="flex flex-wrap gap-2">
                              <button type="button" className="btn btn-sm btn-primary" disabled={busy || !draftValid(editing.draft)} onClick={saveEdit}>Save</button>
                              <button type="button" className="btn btn-sm" disabled={busy} onClick={() => setEditing(null)}>Cancel</button>
                            </div>
                          </div>
                        )
                        : (
                          <div className="flex items-center justify-between gap-3">
                            <div className="min-w-0">
                              <p className="flex flex-wrap items-center gap-x-2">
                                <span className="min-w-0 font-medium text-ink wrap-anywhere">{k.name}</span>
                                <span className="badge">MCP</span>
                              </p>
                              <p className="text-xs text-sub wrap-anywhere">{scopeSummary(k.scopes)}</p>
                              <Times {...k} />
                            </div>
                            <div className="flex shrink-0 items-center gap-1">
                              <button type="button" className="btn btn-sm btn-ghost" aria-label={`Edit ${k.name}`} disabled={busy} onClick={() => startEdit(k)}>Edit</button>
                              <button type="button" className="btn btn-sm btn-ghost btn-quiet-danger" aria-label={`Revoke ${k.name}`} disabled={busy} onClick={() => revoke(k.id)}>Revoke</button>
                            </div>
                          </div>
                        )}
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
