import { Check, X } from 'lucide-react'
import type { ReactNode } from 'react'

// Toast says what happened and offers the next step: undo an action, or load
// a newer version. Without an action it can only be dismissed.
export function Toast({ message, busy, icon, actionLabel = 'Undo', onAction, onDismiss }: {
  message: string
  busy: boolean
  icon?: ReactNode
  actionLabel?: string
  onAction?: () => void
  onDismiss?: () => void
}) {
  return (
    <div role="status" className="toast">
      {icon ?? <Check size={18} className="shrink-0 text-gain" />}
      <span className="flex-1 text-ink">{message}</span>
      {onAction && (
        <button
          type="button"
          disabled={busy}
          onClick={onAction}
          className="btn btn-ghost text-accent"
        >
          {actionLabel}
        </button>
      )}
      {onDismiss && (
        <button type="button" onClick={onDismiss} className="icon-btn -mr-2" aria-label="Dismiss"><X size={16} /></button>
      )}
    </div>
  )
}
