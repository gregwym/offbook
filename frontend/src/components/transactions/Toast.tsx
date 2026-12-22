import { Check } from 'lucide-react'

// Toast says what an action did and offers to undo it.
export function Toast({ message, busy, onUndo, onDismiss }: {
  message: string
  busy: boolean
  onUndo?: () => void
  onDismiss: () => void
}) {
  return (
    <div
      role="status"
      className="fixed inset-x-4 bottom-4 z-30 flex items-center gap-3 rounded-md border border-gray-200 bg-surface px-4 py-3 text-sm shadow-lg sm:left-auto sm:max-w-md"
    >
      <Check size={18} className="shrink-0 text-emerald-600" />
      <span className="flex-1 text-gray-900">{message}</span>
      {onUndo && (
        <button
          type="button"
          disabled={busy}
          onClick={onUndo}
          className="min-h-9 rounded-md px-2 text-sm font-medium text-indigo-700 hover:bg-indigo-50 disabled:opacity-50"
        >
          Undo
        </button>
      )}
      <button type="button" onClick={onDismiss} className="text-gray-400 hover:text-gray-700" aria-label="Dismiss">×</button>
    </div>
  )
}
