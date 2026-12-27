import { useId, useState, type FormEvent } from 'react'
import { Pause, Play } from 'lucide-react'
import { errMsg } from '../lib/errors'
import type { PlaidItem } from '../types/plaid'

type Change = { sync_paused?: boolean; reauth_reminder_days?: number }

// ConnectionPreferences pauses one connection's automatic sync and sets how
// long to wait before asking for a new sign-in (#1174). It shows only what the
// server saved; a failed save keeps what was typed for another try.
export function ConnectionPreferences({ item, label, onSave }: {
  item: PlaidItem
  label: string
  onSave: (change: Change) => Promise<void>
}) {
  const id = useId()
  // Null while the field shows the saved number.
  const [draft, setDraft] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const paused = !!item.sync_paused

  const save = async (change: Change) => {
    setSaving(true)
    setSaved(false)
    setError(null)
    try {
      await onSave(change)
      if (change.reauth_reminder_days !== undefined) {
        setDraft(null)
        setSaved(true)
      }
    } catch (e) {
      setError(`Couldn’t save: ${errMsg(e)}`)
    } finally {
      setSaving(false)
    }
  }

  const submit = (event: FormEvent) => {
    event.preventDefault()
    const days = (draft ?? String(item.reauth_reminder_days ?? 0)).trim()
    if (!/^\d+$/.test(days)) {
      setSaved(false)
      setError('Enter a whole number of days, 0 or more.')
      return
    }
    void save({ reauth_reminder_days: Number(days) })
  }

  return (
    <div className="flex w-full flex-wrap items-center gap-x-4 gap-y-2 md:pl-13">
      <button type="button" onClick={() => void save({ sync_paused: !paused })} disabled={saving} className="btn btn-sm" aria-label={`${paused ? 'Resume' : 'Pause'} auto-sync for ${label}`}>
        {paused ? <Play size={14} /> : <Pause size={14} />}
        {paused ? 'Resume' : 'Pause auto-sync'}
      </button>
      <form onSubmit={submit} className="flex min-w-0 flex-wrap items-center gap-2 text-xs text-sub">
        <label htmlFor={id}>Reauthorization reminder after</label>
        <input
          id={id}
          className="input input-sm w-20"
          type="text"
          inputMode="numeric"
          autoComplete="off"
          aria-label={`Reminder days for ${label}`}
          value={draft ?? String(item.reauth_reminder_days ?? 0)}
          onChange={(e) => {
            setDraft(e.target.value)
            setSaved(false)
          }}
          disabled={saving}
        />
        <span>days since last successful sync</span>
        <button type="submit" disabled={saving} className="btn btn-sm" aria-label={`Save reminder days for ${label}`}>Save</button>
        {saved && <span role="status" className="text-gain">Saved</span>}
      </form>
      {error && <p role="alert" className="note note-warn w-full">{error}</p>}
    </div>
  )
}
