import { useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { refreshPrices } from '../../api/prices'

// RefreshPricesButton triggers the user-initiated price refresh (ADR-0014
// Phase 1). Clicking is the egress consent: public symbols and calendar
// ranges go upstream. On success the page data reloads so valuations pick up the
// fresh observations; skipped symbols are surfaced, not hidden.
export function RefreshPricesButton({ onRefreshed }: { onRefreshed: (historyIncomplete: boolean) => void }) {
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  const run = async () => {
    setBusy(true)
    setNote(null)
    setError(null)
    try {
      const r = await refreshPrices()
      const parts = [`${r.refreshed} price${r.refreshed === 1 ? '' : 's'} refreshed`]
      if (r.skipped.length > 0) parts.push(`not updated: ${r.skipped.join(', ')}`)
      if (r.historical > 0) parts.push(`${r.historical} historical prices added`)
      if (r.history_incomplete) parts.push('Some days are missing. Refresh again to retry.')
      setNote(parts.join(' · '))
      onRefreshed(r.history_incomplete)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'refresh failed')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex shrink-0 flex-col items-end gap-1">
      <button
        type="button"
        onClick={() => void run()}
        disabled={busy}
        title="Refresh current prices and fill gaps in crypto history. Coinbase receives USD pairs and date ranges. USDC is estimated locally at $1 for missing days."
        className="inline-flex items-center gap-1.5 rounded-md border border-gray-300 bg-surface px-3 py-1.5 text-sm text-gray-700 hover:bg-gray-50 disabled:opacity-50"
      >
        <RefreshCw size={14} className={busy ? 'animate-spin' : undefined} />
        {busy ? 'Refreshing…' : 'Refresh prices'}
      </button>
      {note && <span role="status" className="max-w-xs text-[11px] text-gray-500">{note}</span>}
      {error && <span className="text-[11px] text-red-600">{error}</span>}
    </div>
  )
}
