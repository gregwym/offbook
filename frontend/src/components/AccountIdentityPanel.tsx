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
    <div className="rounded-md border border-gray-200">
      <button
        type="button"
        onClick={() => void toggle()}
        aria-expanded={expanded}
        className="flex w-full items-center justify-between px-4 py-3 text-sm font-medium text-gray-700 hover:bg-gray-50"
      >
        <span>Holder and account numbers</span>
        <span className="text-xs text-gray-500">{expanded ? 'Hide' : 'Show'}</span>
      </button>
      {expanded && (
        <div className="space-y-3 border-t border-gray-200 px-4 py-3">
          {!saved && !error && <div className="text-sm text-gray-500">Loading…</div>}
          {error && <div role="alert" className="text-sm text-red-700">{error}</div>}
          {saved && (
            <>
              {FIELDS.map(([field, label]) => (
                <div key={field}>
                  <label htmlFor={`identity-${field}`} className="mb-1 block text-xs font-medium text-gray-600">
                    {label}
                  </label>
                  <div className="flex items-stretch gap-2">
                    <input
                      id={`identity-${field}`}
                      type={revealed[field] ? 'text' : 'password'}
                      value={edits[field] ?? saved[field]}
                      onChange={(e) => setEdits({ ...edits, [field]: e.target.value })}
                      autoComplete="off"
                      className="min-w-0 flex-1 rounded border border-gray-300 px-2 py-1 text-sm"
                    />
                    <button
                      type="button"
                      onClick={() => setRevealed({ ...revealed, [field]: !revealed[field] })}
                      className="rounded border border-gray-300 px-2 text-gray-600 hover:bg-gray-100"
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
                  className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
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
