import { useState } from 'react'
import { Sparkles, X } from 'lucide-react'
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
      setMessage(`Rule "${pattern}" created, but applying it failed. Nothing was changed; try again.`)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="toast items-start">
      <Sparkles size={18} className="mt-0.5 text-gain" />
      <div className="flex-1">
        <div className="font-medium text-ink">{message}</div>
        <div className="mt-2 flex gap-2">
          <Link to="/rules" className="btn btn-sm" onClick={onDismiss}>
            View rules
          </Link>
          <button
            type="button"
            disabled={busy}
            onClick={() => void apply()}
            className="btn btn-sm btn-primary"
          >
            {busy ? 'Applying…' : 'Apply to existing transactions'}
          </button>
        </div>
      </div>
      <button type="button" onClick={onDismiss} className="icon-btn -mr-2 -mt-1" aria-label="Dismiss"><X size={16} /></button>
    </div>
  )
}
