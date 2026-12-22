import { useState } from 'react'
import { Sparkles } from 'lucide-react'
import { Link } from 'react-router-dom'
import { formatApplyResult } from '../../lib/ruleChanges'
import { useRulesStore } from '../../store/rulesStore'

// RuleCreatedToast follows a rule made from a transaction. A new rule only
// touches later transactions until the owner applies it to the existing ones.
export function RuleCreatedToast({ pattern, onApplied, onDismiss }: {
  pattern: string
  onApplied: () => void
  onDismiss: () => void
}) {
  const applyRules = useRulesStore((s) => s.apply)
  const [message, setMessage] = useState(`Rule "${pattern}" created.`)
  const [busy, setBusy] = useState(false)
  const apply = async () => {
    setBusy(true)
    try {
      setMessage(formatApplyResult(await applyRules()))
      onApplied()
    } catch {
      // The rules store shows the error.
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="fixed bottom-4 right-4 z-30 flex max-w-md items-start gap-3 rounded-md border border-emerald-200 bg-surface px-4 py-3 text-sm shadow-lg">
      <Sparkles size={18} className="mt-0.5 text-emerald-600" />
      <div className="flex-1">
        <div className="font-medium text-gray-900">{message}</div>
        <div className="mt-2 flex gap-2">
          <Link to="/rules" className="rounded-md border border-gray-300 px-2 py-1 text-xs text-gray-700 hover:bg-gray-50" onClick={onDismiss}>
            View rules
          </Link>
          <button
            type="button"
            disabled={busy}
            onClick={() => void apply()}
            className="rounded-md bg-emerald-600 px-2 py-1 text-xs font-medium text-white hover:bg-emerald-700 disabled:opacity-50"
          >
            {busy ? 'Applying…' : 'Apply to existing transactions'}
          </button>
        </div>
      </div>
      <button type="button" onClick={onDismiss} className="ml-1 text-gray-400 hover:text-gray-700" aria-label="Dismiss">×</button>
    </div>
  )
}
