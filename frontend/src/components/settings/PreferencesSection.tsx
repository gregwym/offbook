import { useState, type FormEvent } from 'react'
import { getUserSettings, updateUserSettings } from '../../api/userSettings'
import { useSavedSettings } from '../../hooks/useSavedSettings'
import { TAX_RATE_ERROR, taxRateChange } from '../../lib/taxRates'
import { Field } from '../Field'
import { LoadFailed } from '../LoadFailed'
import { SettingsCard } from './SettingsCard'

// PreferencesSection is the home of a person's own calculation and sorting
// choices. Net worth and Organize edit the same values where they are used.
export function PreferencesSection() {
  return (
    <div className="flex flex-col gap-4">
      <TaxRates />
      <CategoryPreferences />
    </div>
  )
}

function TaxRates() {
  const { settings, failed, saving, error, saved, load, save } = useSavedSettings('settings/user', getUserSettings, updateUserSettings)
  // null shows the saved rate; typing overrides it until it is saved.
  const [long, setLong] = useState<string | null>(null)
  const [short, setShort] = useState<string | null>(null)
  const longText = long ?? settings?.long_term_tax_rate ?? ''
  const shortText = short ?? settings?.short_term_tax_rate ?? ''
  const change = settings && taxRateChange(settings, longText, shortText)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (change && await save(change)) {
      setLong(null)
      setShort(null)
    }
  }
  return (
    <SettingsCard title="Tax rates" sub="For the after-tax estimate of your net worth." saved={saved}>
      {error && <p role="alert" className="note note-error mb-4">{error}</p>}
      {!settings && (failed ? <LoadFailed what="your tax rates" retry={() => void load()} /> : <p className="text-soft">Loading your tax rates…</p>)}
      {settings && (
        <form onSubmit={(e) => void submit(e)}>
          <div className="flex flex-wrap items-end gap-3">
            <Field label="Long-term gains (%)" className="block min-w-32 flex-1">
              <input inputMode="decimal" value={longText} onChange={(e) => setLong(e.target.value)} placeholder="e.g. 20" className="input w-full" />
            </Field>
            <Field label="Short-term gains (%)" className="block min-w-32 flex-1">
              <input inputMode="decimal" value={shortText} onChange={(e) => setShort(e.target.value)} placeholder="e.g. 35" className="input w-full" />
            </Field>
            <button type="submit" className="btn" disabled={saving || !change || Object.keys(change).length === 0}>Save</button>
          </div>
          {!change && <p role="alert" className="mt-2 text-xs text-loss">{TAX_RATE_ERROR}</p>}
        </form>
      )}
    </SettingsCard>
  )
}

function CategoryPreferences() {
  const { settings, failed, saving, error, saved, load, save } = useSavedSettings('settings/user', getUserSettings, updateUserSettings)
  const [typed, setTyped] = useState<string | null>(null)
  const text = typed ?? settings?.classification_preferences ?? ''
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (await save({ classification_preferences: text })) setTyped(null)
  }
  return (
    <SettingsCard title="Category preferences" sub="Say in your own words how you want things sorted. The AI puts this first, also when it sorts new transactions." saved={saved}>
      {error && <p role="alert" className="note note-error mb-4">{error}</p>}
      {!settings && (failed ? <LoadFailed what="your category preferences" retry={() => void load()} /> : <p className="text-soft">Loading your category preferences…</p>)}
      {settings && (
        <form onSubmit={(e) => void submit(e)}>
          <textarea
            aria-label="Your category preferences"
            rows={4}
            value={text}
            onChange={(e) => setTyped(e.target.value)}
            placeholder="Costco is always Groceries. Tea shops go in Coffee."
            className="input w-full"
          />
          <button type="submit" className="btn mt-3" disabled={saving || text.trim() === settings.classification_preferences}>Save</button>
        </form>
      )}
    </SettingsCard>
  )
}
