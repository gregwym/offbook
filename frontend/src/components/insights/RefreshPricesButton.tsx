import { useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { refreshPrices } from '../../api/prices'
import { Toast } from '../transactions/Toast'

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
    <>
      <button
        type="button"
        onClick={() => void run()}
        disabled={busy}
        aria-label="Refresh prices"
        title="Refresh prices. Gets current prices and any missing daily closes since you first bought each holding. Only symbols and dates are sent."
        className="icon-btn icon-btn-boxed"
      >
        <RefreshCw size={16} className={busy ? 'animate-spin' : undefined} />
      </button>
      {busy && <p role="status" className="basis-full text-right text-xs text-sub">Refreshing prices…</p>}
      {/* The button can sit in a pinned header, where a line that stays would cover the page. */}
      {note && <Toast message={note} busy={false} onDismiss={() => setNote(null)} />}
      {error && <p role="alert" className="basis-full text-right text-xs text-loss">{error}</p>}
    </>
  )
}
