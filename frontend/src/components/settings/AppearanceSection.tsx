import { Palette } from 'lucide-react'
import { setThemePreference, type ThemePreference, useThemePreference } from '../../lib/theme'

const THEME_OPTIONS: Array<{ value: ThemePreference; label: string; hint: string }> = [
  { value: 'system', label: 'System', hint: 'Follow this device setting' },
  { value: 'light', label: 'Light', hint: 'Always use light colors' },
  { value: 'dark', label: 'Dark', hint: 'Always use dark colors' },
]

// AppearanceSection stores the theme preference per device in localStorage;
// it needs no account or backend field, so sign-in and setup pages match.
export function AppearanceSection() {
  const theme = useThemePreference()
  return (
    <section id="appearance" aria-labelledby="appearance-heading" className="rounded-lg border border-gray-200 bg-surface">
      <div className="flex items-center gap-2 border-b border-gray-200 px-5 py-3">
        <Palette size={16} className="text-gray-500" />
        <h2 id="appearance-heading" className="text-base font-medium text-gray-900">Appearance</h2>
      </div>
      <div className="px-5 py-4">
        <p className="text-sm text-gray-600">Choose how Offbook looks on this device.</p>
        <fieldset className="mt-3">
          <legend className="sr-only">Theme</legend>
          <div className="grid gap-2 sm:grid-cols-3">
            {THEME_OPTIONS.map((option) => {
              const checked = theme === option.value
              const hintID = `appearance-${option.value}-hint`
              return (
                <label
                  key={option.value}
                  className={[
                    'flex cursor-pointer items-start gap-2 rounded-md border p-3',
                    checked ? 'border-indigo-500 bg-indigo-50' : 'border-gray-200 hover:bg-gray-50',
                  ].join(' ')}
                >
                  <input
                    type="radio"
                    name="appearance-theme"
                    value={option.value}
                    checked={checked}
                    onChange={() => setThemePreference(option.value)}
                    aria-label={option.label}
                    aria-describedby={hintID}
                    className="mt-0.5"
                  />
                  <div>
                    <div className="text-sm font-medium text-gray-900">{option.label}</div>
                    <div id={hintID} className="text-xs text-gray-600">{option.hint}</div>
                  </div>
                </label>
              )
            })}
          </div>
        </fieldset>
      </div>
    </section>
  )
}
