import { Check, X } from 'lucide-react'

// Toast says what an action did and offers to undo it.
export function Toast({ message, busy, onUndo, onDismiss }: {
  message: string
  busy: boolean
  onUndo?: () => void
  onDismiss: () => void
}) {
  return (
    <div role="status" className="toast">
      <Check size={18} className="shrink-0 text-gain" />
      <span className="flex-1 text-ink">{message}</span>
      {onUndo && (
        <button
          type="button"
          disabled={busy}
          onClick={onUndo}
          className="btn btn-ghost text-accent"
        >
          Undo
        </button>
      )}
      <button type="button" onClick={onDismiss} className="icon-btn -mr-2" aria-label="Dismiss"><X size={16} /></button>
    </div>
  )
}
