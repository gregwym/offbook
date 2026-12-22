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
    <section className="rounded-lg border border-gray-200 bg-surface">
      <div className="flex items-center gap-2 border-b border-gray-200 px-5 py-3">
        <Info size={16} className="text-gray-500" />
        <h2 className="text-base font-medium text-gray-900">About</h2>
      </div>
      <div className="px-5 py-4">
        <div className="grid gap-2 text-sm sm:flex sm:items-baseline sm:justify-between">
          <span className="shrink-0 text-gray-500">Build version</span>
          <span className="font-mono wrap-anywhere text-gray-900">{version ?? '…'}</span>
        </div>
      </div>
    </section>
  )
}
