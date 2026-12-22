import { useState } from 'react'
import { Eye, X } from 'lucide-react'
import { transactionCount } from '../../lib/transactionRows'

const RECENT = 24 * 60 * 60 * 1000

// ReviewBanner points at rows to review after a sync in the last day. It stays
// dismissed until the next sync: render it with syncedAt as its key.
export function ReviewBanner({ syncedAt, count, onShow }: { syncedAt: string; count: number; onShow: () => void }) {
  const key = `txn-review-banner:${syncedAt}`
  const [visible, setVisible] = useState(() => Date.now() - new Date(syncedAt).getTime() < RECENT && !wasDismissed(key))
  if (!visible) return null
  const dismiss = () => {
    setVisible(false)
    try { window.localStorage.setItem(key, '1') } catch { /* private mode */ }
  }
  return (
    <div className="mt-4 flex items-start justify-between gap-3 rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-900">
      <div className="flex items-start gap-2">
        <Eye size={16} className="mt-0.5 shrink-0" />
        <span>
          {transactionCount(count)} to review after the recent sync —{' '}
          <button type="button" onClick={onShow} className="underline hover:text-amber-700">show needs review</button>
          .
        </span>
      </div>
      <button type="button" onClick={dismiss} aria-label="Dismiss banner" className="text-amber-700 hover:text-amber-900">
        <X size={14} />
      </button>
    </div>
  )
}

function wasDismissed(key: string): boolean {
  try { return window.localStorage.getItem(key) === '1' } catch { return false }
}
