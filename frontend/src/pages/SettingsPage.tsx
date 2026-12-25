import { ChartLine, ChevronRight, Info, KeyRound, Landmark, Palette, Sparkles, Tags } from 'lucide-react'
import { Navigate, NavLink, useParams } from 'react-router-dom'
import { BackLink } from '../components/BackLink'
import { GlobalAISettingsSection } from '../components/GlobalAISettingsSection'
import { LinkedInstitutions } from '../components/LinkedInstitutions'
import { MCPKeySection } from '../components/MCPKeySection'
import { PageHeader } from '../components/PageHeader'
import { AboutSection } from '../components/settings/AboutSection'
import { AppearanceSection } from '../components/settings/AppearanceSection'
import { CategoriesSection } from '../components/settings/CategoriesSection'
import { PriceSettingsSection } from '../components/settings/PriceSettingsSection'

const SECTIONS = [
  { key: 'appearance', label: 'Appearance', icon: Palette, Body: AppearanceSection },
  { key: 'categories', label: 'Categories', icon: Tags, Body: CategoriesSection },
  { key: 'institutions', label: 'Linked institutions', icon: Landmark, Body: LinkedInstitutions },
  { key: 'prices', label: 'Market prices', icon: ChartLine, Body: PriceSettingsSection },
  { key: 'ai', label: 'AI settings', icon: Sparkles, Body: GlobalAISettingsSection },
  { key: 'mcp', label: 'AI assistant access', icon: KeyRound, Body: MCPKeySection },
  { key: 'about', label: 'About', icon: Info, Body: AboutSection },
]

// Every section has its own address. A phone shows the list first and then one
// section; a wider screen shows both, starting with the first one.
export function SettingsPage() {
  const { section } = useParams()
  const current = SECTIONS.find((s) => s.key === section)
  if (section && !current) return <Navigate to="/settings" replace />
  const { key, Body } = current ?? SECTIONS[0]
  return (
    <div>
      {current && <div className="md:hidden"><BackLink to="/settings" label="Settings" /></div>}
      <div className={current ? 'max-md:sr-only' : ''}><PageHeader title="Settings" /></div>
      <div className="grid items-start gap-4 md:grid-cols-[13.5rem_minmax(0,1fr)] lg:grid-cols-[15.5rem_minmax(0,1fr)] lg:gap-5">
        <nav aria-label="Settings sections" className={`card p-1.5 ${current ? 'max-md:hidden' : ''}`}>
          {SECTIONS.map((s) => (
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
        </nav>
        <div className={current ? '' : 'max-md:hidden'}><Body key={key} /></div>
      </div>
    </div>
  )
}
