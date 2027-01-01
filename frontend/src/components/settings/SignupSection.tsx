import { getServerSettings, updateServerSettings } from '../../api/serverSettings'
import { useSavedSettings } from '../../hooks/useSavedSettings'
import type { SignupMode } from '../../types/auth'
import { LoadFailed } from '../LoadFailed'
import { SettingsCard } from './SettingsCard'

const MODES: Array<{ value: SignupMode; label: string; about: string }> = [
  { value: 'invite_only', label: 'By invitation', about: 'A new person needs an invite link from a household owner.' },
  { value: 'local_multi_tenant', label: 'Open', about: 'Anyone who can open this server can create an account.' },
]

// SignupSection decides who can create an account on this server. Accounts
// that exist already keep working either way.
export function SignupSection() {
  const { settings, failed, saving, error, saved, load, save } = useSavedSettings('settings/server', getServerSettings, updateServerSettings)
  const current = MODES.find((mode) => mode.value === settings?.signup_mode)

  return (
    <SettingsCard title="New accounts" saved={saved}>
      {error && <p role="alert" className="note note-error mb-4">{error}</p>}
      {!settings && (failed
        ? <LoadFailed what="the sign-up settings" retry={() => void load()} />
        : <p className="text-soft">Loading sign-up settings…</p>)}
      {settings?.can_manage && (
        <fieldset className="space-y-3">
          <legend className="sr-only">Who can create an account</legend>
          {MODES.map((mode) => (
            <label key={mode.value} className="flex items-start gap-3">
              <input
                type="radio"
                name="signup-mode"
                className="mt-0.5"
                checked={settings.signup_mode === mode.value}
                disabled={saving}
                onChange={() => void save({ signup_mode: mode.value })}
              />
              <span>
                <span className="font-medium text-ink">{mode.label}</span>
                <span className="block text-[0.8125rem] text-sub">{mode.about}</span>
              </span>
            </label>
          ))}
        </fieldset>
      )}
      {settings && !settings.can_manage && current && (
        <p><span className="font-medium text-ink">{current.label}.</span> <span className="text-sub">{current.about}</span></p>
      )}
    </SettingsCard>
  )
}
