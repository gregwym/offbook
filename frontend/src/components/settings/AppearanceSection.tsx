import { Monitor, Moon, Sun } from 'lucide-react'
import { setThemePreference, type ThemePreference, useThemePreference } from '../../lib/theme'
import { SettingsCard } from './SettingsCard'
import { TabOrderSection } from './TabOrderSection'

const THEME_OPTIONS: Array<{ value: ThemePreference; label: string; icon: typeof Sun }> = [
  { value: 'system', label: 'System', icon: Monitor },
  { value: 'light', label: 'Light', icon: Sun },
  { value: 'dark', label: 'Dark', icon: Moon },
]

// AppearanceSection stores the theme preference per device in localStorage;
// it needs no account or backend field, so sign-in and setup pages match.
export function AppearanceSection() {
  const theme = useThemePreference()
  return (
    <div className="flex flex-col gap-4">
      <SettingsCard title="Appearance" sub="Choose how Offbook looks on this device.">
        <fieldset>
          <legend className="sr-only">Theme</legend>
          <div className="grid grid-cols-3 gap-2.5 md:gap-4">
            {THEME_OPTIONS.map((option) => (
              <label key={option.value} className="group relative flex cursor-pointer flex-col gap-2 rounded-xl border border-line p-2 has-checked:border-accent has-checked:bg-tint has-focus-visible:outline-3 has-focus-visible:outline-accent/60 md:p-2.5">
                <Preview look={option.value} />
                <span className="flex items-center gap-1.5 pb-0.5 pl-0.5 text-[0.8125rem] font-medium text-body group-has-checked:text-accent">
                  <input
                    type="radio"
                    name="appearance-theme"
                    value={option.value}
                    checked={theme === option.value}
                    onChange={() => setThemePreference(option.value)}
                    className="absolute inset-0 size-full cursor-pointer opacity-0"
                  />
                  <option.icon size={15} aria-hidden="true" /> {option.label}
                </span>
              </label>
            ))}
          </div>
        </fieldset>
      </SettingsCard>
      <TabOrderSection />
    </div>
  )
}

// Preview is the page in miniature. Its colors stay the same in either theme.
function Preview({ look }: { look: ThemePreference }) {
  return (
    <svg viewBox="0 0 120 70" aria-hidden="true" className="block w-full rounded-lg">
      <Mini dark={look === 'dark'} />
      {look === 'system' && <g style={{ clipPath: 'polygon(100% 0, 100% 100%, 0 100%)' }}><Mini dark /></g>}
    </svg>
  )
}

function Mini({ dark }: { dark: boolean }) {
  const [canvas, surface, line, accent] = dark ? ['#111424', '#2a3048', '#4a5270', '#a396ff'] : ['#eceff6', '#ffffff', '#d3d9e6', '#6652ef']
  return (
    <>
      <path d="M0 0h120v70H0z" fill={canvas} />
      <path d="M0 0h18v70H0z" fill="#16182e" />
      <rect x="26" y="9" width="40" height="5" rx="2.5" fill={line} />
      <rect x="26" y="21" width="86" height="40" rx="5" fill={surface} />
      <path d="M33 52l16-12 14 6 18-15 24 8" fill="none" stroke={accent} strokeWidth="3" strokeLinecap="round" strokeLinejoin="round" />
    </>
  )
}
