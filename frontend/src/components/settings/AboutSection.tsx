import { useEffect, useState } from 'react'
import { Info } from 'lucide-react'
import { getHealth } from '../../api/health'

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
    <section className="card">
      <div className="flex items-center gap-2 border-b border-line px-5 py-3">
        <Info size={16} className="text-sub" />
        <h2 className="text-base font-medium text-ink">About</h2>
      </div>
      <div className="px-5 py-4">
        <div className="grid gap-2 text-sm sm:flex sm:items-baseline sm:justify-between">
          <span className="shrink-0 text-sub">Build version</span>
          <span className="font-mono wrap-anywhere text-ink">{version ?? '…'}</span>
        </div>
      </div>
    </section>
  )
}
