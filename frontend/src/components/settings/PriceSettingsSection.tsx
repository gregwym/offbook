import { useCallback, useEffect, useState } from 'react'
import { errMsg } from '../../lib/errors'
import { getUserSettings, updateUserSettings } from '../../api/userSettings'
import { useFlash } from '../../hooks/useFlash'
import type { UserSettingsView } from '../../types/userSettings'
import { LoadFailed } from '../LoadFailed'
import { SettingsCard } from './SettingsCard'

// PriceSettingsSection owns the scheduled price refresh opt-in (#338
// Phase 3). Kept separate from the AI section: it's a different egress
// consent (price providers, not AI providers), per ADR-0014 §3.
export function PriceSettingsSection() {
  const [settings, setSettings] = useState<UserSettingsView | null>(null)
  const [saving, setSaving] = useState(false)
  const [failed, setFailed] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [saved, showSaved] = useFlash<string>(1500)

  const load = useCallback(() => getUserSettings()
    .then((v) => { setSettings(v); setFailed(false) })
    .catch(() => setFailed(true)), [])
  useEffect(() => { void load() }, [load])

  const toggle = async (enabled: boolean) => {
    setSaving(true)
    setError(null)
    try {
      const v = await updateUserSettings({ auto_price_refresh: enabled })
      setSettings(v)
      showSaved('Saved')
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setSaving(false)
    }
  }

  return (
    <SettingsCard title="Market prices" saved={saved}>
      {error && <p role="alert" className="note note-error mb-4">{error}</p>}
      {!settings && (failed
        ? <LoadFailed what="your price settings" retry={() => void load()} />
        : <p className="text-soft">Loading price settings…</p>)}
      {settings && (
        <label className="flex items-start gap-3">
          <input
            type="checkbox"
            className="mt-0.5"
            checked={settings.auto_price_refresh}
            onChange={(e) => void toggle(e.target.checked)}
            disabled={saving}
          />
          <span>
            <span className="font-medium text-ink">Refresh prices automatically (daily)</span>
            <span className="mt-1 block text-[0.8125rem] text-sub">
              Saves each day’s closing price overnight, from the day you first bought a holding. An older
              purchase you add later gets its prices within minutes. Accounts that count in your household’s
              reports get theirs too.
            </span>
            <span className="mt-1 block text-[0.8125rem] text-sub">
              Sends only symbols and dates to CoinGecko and Coinbase (crypto), Frankfurter
              (ECB exchange rates), Yahoo Finance (stocks and funds) and, when the server has a key,
              Alpha Vantage for what Yahoo leaves out.
            </span>
          </span>
        </label>
      )}
    </SettingsCard>
  )
}
