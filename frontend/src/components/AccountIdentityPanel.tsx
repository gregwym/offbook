import { useState } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import { getAccountIdentity, saveAccountIdentity } from '../api/accounts'
import type { AccountIdentity } from '../types/account'
import { errMsg } from '../lib/errors'

const FIELDS: [keyof AccountIdentity, string][] = [
  ['holder_name', 'Holder name'],
  ['account_number', 'Account number'],
  ['routing_number', 'Routing number'],
  ['address', 'Address'],
]

// A closed section of the account form. Its values are fetched when the owner
// opens it, and masked until they reveal one.
export function AccountIdentityPanel({ accountID }: { accountID: number }) {
  const [expanded, setExpanded] = useState(false)
  const [saved, setSaved] = useState<AccountIdentity | null>(null)
  // Only these are sent, so another window's changes to other fields stay.
  const [edits, setEdits] = useState<Partial<AccountIdentity>>({})
  const [error, setError] = useState<string | null>(null)
  const [revealed, setRevealed] = useState<Partial<Record<keyof AccountIdentity, boolean>>>({})
  const [saving, setSaving] = useState(false)

  const toggle = async () => {
    setExpanded(!expanded)
    if (expanded || saved) return
    setError(null)
    try {
      setSaved(await getAccountIdentity(accountID))
    } catch (err) {
      setError(errMsg(err))
    }
  }

  const save = async () => {
    setSaving(true)
    setError(null)
    try {
      setSaved(await saveAccountIdentity(accountID, edits))
      setEdits({})
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="rounded-lg border border-line">
      <button
        type="button"
        onClick={() => void toggle()}
        aria-expanded={expanded}
        className="flex w-full items-center justify-between px-4 py-3 text-sm font-medium text-body hover:bg-muted"
      >
        <span>Holder and account numbers</span>
        <span className="text-xs text-sub">{expanded ? 'Hide' : 'Show'}</span>
      </button>
      {expanded && (
        <div className="space-y-3 border-t border-line px-4 py-3">
          {!saved && !error && <div className="text-sm text-sub">Loading…</div>}
          {error && <div role="alert" className="text-sm text-loss">{error}</div>}
          {saved && (
            <>
              {FIELDS.map(([field, label]) => (
                <div key={field}>
                  <label htmlFor={`identity-${field}`} className="mb-1 block text-xs font-medium text-sub">
                    {label}
                  </label>
                  <div className="flex items-stretch gap-2">
                    <input
                      id={`identity-${field}`}
                      type={revealed[field] ? 'text' : 'password'}
                      value={edits[field] ?? saved[field]}
                      onChange={(e) => setEdits({ ...edits, [field]: e.target.value })}
                      autoComplete="off"
                      className="input input-sm min-w-0 flex-1"
                    />
                    <button
                      type="button"
                      onClick={() => setRevealed({ ...revealed, [field]: !revealed[field] })}
                      className="btn"
                      aria-label={`${revealed[field] ? 'Hide' : 'Reveal'} ${label.toLowerCase()}`}
                    >
                      {revealed[field] ? <EyeOff size={14} /> : <Eye size={14} />}
                    </button>
                  </div>
                </div>
              ))}
              <div className="flex justify-end">
                <button
                  type="button"
                  onClick={() => void save()}
                  disabled={saving || Object.keys(edits).length === 0}
                  className="btn btn-primary"
                >
                  {saving ? 'Saving…' : 'Save details'}
                </button>
              </div>
            </>
          )}
        </div>
      )}
    </div>
  )
}
