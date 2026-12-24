import { useEffect, useState } from 'react'
import { Check, RefreshCw } from 'lucide-react'
import { errMsg } from '../../lib/errors'
import { getUserSettings, updateUserSettings } from '../../api/userSettings'
import type { UserSettingsView } from '../../types/userSettings'

// Per-protocol presentation. Internal values stay claude|ollama|openai for
// wire stability; the UI frames them as protocols.
// PriceSettingsSection owns the scheduled price refresh opt-in (#338
// Phase 3). Kept separate from the AI section: it's a different egress
// consent (price providers, not AI providers), per ADR-0014 §3.
export function PriceSettingsSection() {
  const [settings, setSettings] = useState<UserSettingsView | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [savedFlash, setSavedFlash] = useState(false)

  useEffect(() => {
    getUserSettings()
      .then((v) => setSettings(v))
      .catch((e: unknown) => setError(errMsg(e)))
  }, [])

  const toggle = async (enabled: boolean) => {
    setSaving(true)
    setError(null)
    try {
      const v = await updateUserSettings({ auto_price_refresh: enabled })
      setSettings(v)
      setSavedFlash(true)
      window.setTimeout(() => setSavedFlash(false), 1500)
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setSaving(false)
    }
  }

  if (!settings) {
    return (
      <section className="card px-5 py-6 text-sm text-soft">
        {error ?? 'Loading price settings…'}
      </section>
    )
  }

  return (
    <section className="card">
      <div className="flex items-center justify-between border-b border-line px-5 py-3">
        <div className="flex items-center gap-2">
          <RefreshCw size={16} className="text-sub" />
          <h2 className="text-base font-medium text-ink">Market Prices</h2>
        </div>
        {savedFlash && (
          <span className="inline-flex items-center gap-1 text-xs text-gain">
            <Check size={14} /> Saved
          </span>
        )}
      </div>

      {error && (
        <div className="note note-error mx-5 mt-3">
          {error}
        </div>
      )}

      <div className="px-5 py-4">
        <label className="flex cursor-pointer items-start gap-3 text-sm">
          <input
            type="checkbox"
            className="mt-0.5"
            checked={settings.auto_price_refresh}
            onChange={(e) => void toggle(e.target.checked)}
            disabled={saving}
          />
          <span>
            <span className="font-medium text-ink">Refresh prices automatically (daily)</span>
            <span className="mt-0.5 block text-xs text-sub">
              Saves each day’s closing price overnight, from the day you first bought a holding. An older
              purchase you add later gets its prices within minutes.
            </span>
            <span className="mt-0.5 block text-xs text-sub">
              Sends only symbols and dates to CoinGecko and Coinbase (crypto), Frankfurter
              (ECB exchange rates), Yahoo Finance (stocks and funds) and, when the server has a key,
              Alpha Vantage for what Yahoo leaves out.
            </span>
          </span>
        </label>
      </div>
    </section>
  )
}
