import {
  ChartLine, ChevronRight, House, Info, KeyRound, Landmark, ListOrdered, Palette, SlidersHorizontal, Sparkles, Tags, UserPlus, UsersRound, type LucideIcon,
} from 'lucide-react'
import type { ComponentType } from 'react'
import { Navigate, NavLink, useParams } from 'react-router-dom'
import { BackLink } from '../components/BackLink'
import { GlobalAISettingsSection } from '../components/GlobalAISettingsSection'
import { LinkedInstitutions } from '../components/LinkedInstitutions'
import { MCPKeySection } from '../components/MCPKeySection'
import { PageHeader } from '../components/PageHeader'
import { AboutSection } from '../components/settings/AboutSection'
import { AppearanceSection } from '../components/settings/AppearanceSection'
import { CategoriesSection } from '../components/settings/CategoriesSection'
import { HouseholdSection } from '../components/settings/HouseholdSection'
import { MembersSection } from '../components/settings/MembersSection'
import { PreferencesSection } from '../components/settings/PreferencesSection'
import { PriceSettingsSection } from '../components/settings/PriceSettingsSection'
import { SignupSection } from '../components/settings/SignupSection'
import { TabOrderSection } from '../components/settings/TabOrderSection'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'

type Section = { key: string; label: string; icon: LucideIcon; Body: ComponentType }
type Group = { label: string; reach: string; sections: Section[] }

// Sections are grouped by who a change reaches, smallest first.
const DEVICE: Group = {
  label: 'This device',
  reach: 'Changes only how Offbook looks on this device.',
  sections: [{ key: 'appearance', label: 'Appearance', icon: Palette, Body: AppearanceSection }],
}
const MINE: Group = {
  label: 'Just you',
  reach: 'Changes only your own Offbook, on all your devices.',
  sections: [
    { key: 'preferences', label: 'Preferences', icon: SlidersHorizontal, Body: PreferencesSection },
    { key: 'tabs', label: 'Tab order', icon: ListOrdered, Body: TabOrderSection },
    { key: 'institutions', label: 'Linked institutions', icon: Landmark, Body: LinkedInstitutions },
    { key: 'mcp', label: 'AI assistant access', icon: KeyRound, Body: MCPKeySection },
  ],
}
const HOUSEHOLD: Group = {
  label: 'Your household',
  reach: 'Changes what everyone in your household sees.',
  sections: [
    { key: 'members', label: 'Members', icon: UsersRound, Body: MembersSection },
    { key: 'household', label: 'Household', icon: House, Body: HouseholdSection },
  ],
}
const SERVER: Group = {
  label: 'Everyone on this server',
  reach: 'Changes this Offbook for everyone.',
  sections: [
    { key: 'prices', label: 'Market prices', icon: ChartLine, Body: PriceSettingsSection },
    { key: 'ai', label: 'AI settings', icon: Sparkles, Body: GlobalAISettingsSection },
    { key: 'categories', label: 'Categories', icon: Tags, Body: CategoriesSection },
    { key: 'signup', label: 'New accounts', icon: UserPlus, Body: SignupSection },
    { key: 'about', label: 'About', icon: Info, Body: AboutSection },
  ],
}

// One page holds every setting, whichever book is open. Every section has its
// own address. A phone shows the list first and then one section; a wider
// screen shows both, starting with the first one.
export function SettingsPage() {
  const { section } = useParams()
  const inHousehold = useScopeStore((s) => s.householdId != null)
  const isAdmin = useAuthStore((s) => s.user?.is_admin === true)
  const groups = inHousehold ? [DEVICE, MINE, HOUSEHOLD, SERVER] : [DEVICE, MINE, SERVER]
  const group = groups.find((g) => g.sections.some((s) => s.key === section))
  const current = group?.sections.find((s) => s.key === section)
  if (section && !current) return <Navigate to="/settings" replace />
  const { key, Body } = current ?? DEVICE.sections[0]
  const shown = group ?? DEVICE
  return (
    <div>
      {current && <div className="md:hidden"><BackLink to="/settings" label="Settings" /></div>}
      <div className={current ? 'max-md:sr-only' : ''}><PageHeader title="Settings" /></div>
      <div className="grid items-start gap-4 md:grid-cols-[13.5rem_minmax(0,1fr)] lg:grid-cols-[15.5rem_minmax(0,1fr)] lg:gap-5">
        <nav aria-label="Settings sections" className={`flex flex-col gap-4 md:gap-2 md:rounded-xl md:border md:border-line md:bg-surface md:p-1.5 md:shadow-card ${current ? 'max-md:hidden' : ''}`}>
          {groups.map((g) => (
            <section key={g.label} aria-label={g.label}>
              <h2 className="px-3 pb-1 text-xs font-medium text-sub md:pt-2">{g.label}</h2>
              <div className="max-md:rounded-xl max-md:border max-md:border-line max-md:bg-surface max-md:p-1.5 max-md:shadow-card">
                {g.sections.map((s) => (
                  <NavLink
                    key={s.key}
                    to={`/settings/${s.key}`}
                    aria-current={s.key === key ? 'page' : undefined}
                    className={`flex min-h-12 items-center gap-3 rounded-lg px-3 font-medium md:min-h-10.5 ${s.key === key ? 'text-body md:bg-tint md:text-accent' : 'text-body hover:bg-muted'}`}
                  >
                    <s.icon size={17} className="shrink-0" aria-hidden="true" />
                    <span className="min-w-0 flex-1">{s.label}</span>
                    <ChevronRight size={16} className="shrink-0 text-soft md:hidden" aria-hidden="true" />
                  </NavLink>
                ))}
              </div>
            </section>
          ))}
        </nav>
        <div className={current ? '' : 'max-md:hidden'}>
          {key !== 'about' && (
            <p className="mb-2.5 px-1 text-[0.8125rem] text-sub">
              <span className="font-medium text-ink">{shown.label}.</span>{' '}
              {shown === SERVER && !isAdmin ? 'Only an administrator can change this.' : shown.reach}
            </p>
          )}
          <Body key={key} />
        </div>
      </div>
    </div>
  )
}
