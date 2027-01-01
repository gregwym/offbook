import { getServerSettings, updateServerSettings } from '../../api/serverSettings'
import { useSavedSettings } from '../../hooks/useSavedSettings'
import { LoadFailed } from '../LoadFailed'
import { SettingsCard } from './SettingsCard'

// PriceSettingsSection turns the daily price update on or off for every
// person on this server. It is a different consent from the AI services: it
// contacts price providers (ADR-0014 §3).
export function PriceSettingsSection() {
  const { settings, failed, saving, error, saved, load, save } = useSavedSettings('settings/server', getServerSettings, updateServerSettings)

  return (
    <SettingsCard title="Market prices" saved={saved}>
      {error && <p role="alert" className="note note-error mb-4">{error}</p>}
      {!settings && (failed
        ? <LoadFailed what="the price settings" retry={() => void load()} />
        : <p className="text-soft">Loading price settings…</p>)}
      {settings && (
        <>
          {settings.can_manage ? (
            <label className="flex items-start gap-3 font-medium text-ink">
              <input
                type="checkbox"
                className="mt-0.5"
                checked={settings.auto_price_refresh}
                onChange={(e) => void save({ auto_price_refresh: e.target.checked })}
                disabled={saving}
              />
              Update prices automatically every day
            </label>
          ) : (
            <p className="font-medium text-ink">Daily price updates are {settings.auto_price_refresh ? 'on' : 'off'}.</p>
          )}
          <div className={`mt-1 space-y-1 text-[0.8125rem] text-sub ${settings.can_manage ? 'pl-6.5' : ''}`}>
            <p>Covers what everyone here holds, from the day each holding was first bought.</p>
            <p>
              Sends only symbols and dates to CoinGecko and Coinbase (crypto), Frankfurter (ECB exchange rates),
              Yahoo Finance (stocks and funds) and, when the server has a key, Alpha Vantage for what Yahoo leaves out.
            </p>
          </div>
        </>
      )}
    </SettingsCard>
  )
}
