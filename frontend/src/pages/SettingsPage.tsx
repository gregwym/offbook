import { useLocation } from 'react-router-dom'
import { LinkedInstitutions } from '../components/LinkedInstitutions'
import { MCPKeySection } from '../components/MCPKeySection'
import { useHashAnchor } from '../hooks/useHashAnchor'
import { GlobalAISettingsSection } from '../components/GlobalAISettingsSection'
import { AppearanceSection } from '../components/settings/AppearanceSection'
import { CategoriesSection } from '../components/settings/CategoriesSection'
import { AboutSection } from '../components/settings/AboutSection'
import { PriceSettingsSection } from '../components/settings/PriceSettingsSection'

export function SettingsPage() {
  // "Manage categories" links land on #categories (#581); the reconnect
  // banner and Accounts pill land on #linked-institutions (#641). The target
  // stays pinned while the sections above it finish loading (#647).
  const { hash } = useLocation()
  useHashAnchor(hash)
  return (
    <div className="space-y-8">
      <div>
        <h1 className="text-2xl font-semibold text-gray-900">Settings</h1>
      </div>
      <AppearanceSection />
      <CategoriesSection />
      <GlobalAISettingsSection />
      <MCPKeySection />
      <PriceSettingsSection />
      <LinkedInstitutions />
      <AboutSection />
    </div>
  )
}
