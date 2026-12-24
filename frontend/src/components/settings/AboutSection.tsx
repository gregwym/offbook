import { useEffect, useState } from 'react'
import { getHealth } from '../../api/health'
import { DetailLine } from '../DetailLine'
import { SettingsCard } from './SettingsCard'

// AboutSection surfaces the running build's git SHA (from GET /health) so
// deploy freshness is verifiable from the UI without shell access (#310).
export function AboutSection() {
  const [version, setVersion] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    void getHealth()
      .then((h) => { if (!cancelled) setVersion(h.version ?? 'unknown') })
      .catch(() => { if (!cancelled) setVersion('unknown') })
    return () => { cancelled = true }
  }, [])

  return (
    <SettingsCard title="About">
      <dl>
        <DetailLine label="Build version"><span className="font-mono font-normal">{version ?? '…'}</span></DetailLine>
      </dl>
    </SettingsCard>
  )
}
