import { useEffect, useState } from 'react'
import { version as release } from '../../../package.json'
import { getHealth } from '../../api/health'
import { DetailLine } from '../DetailLine'
import { SettingsCard } from './SettingsCard'

// AboutSection names the release this page belongs to, and the running
// server's git SHA (from GET /health) so deploy freshness is verifiable from
// the UI without shell access (#310).
export function AboutSection() {
  const [build, setBuild] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    void getHealth()
      .then((h) => { if (!cancelled) setBuild(h.version ?? 'unknown') })
      .catch(() => { if (!cancelled) setBuild('unknown') })
    return () => { cancelled = true }
  }, [])

  return (
    <SettingsCard title="About">
      <dl>
        <DetailLine label="Version">{release}</DetailLine>
        <DetailLine label="Build"><span className="font-mono font-normal">{build ?? '…'}</span></DetailLine>
      </dl>
    </SettingsCard>
  )
}
