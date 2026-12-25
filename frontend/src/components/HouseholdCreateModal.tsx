import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { createHousehold } from '../api/households'
import { ModalShell } from './ModalShell'
import { useScopeStore } from '../store/scopeStore'
import { SCOPE_HOUSEHOLD } from '../types/scope'
import { errMsg } from '../lib/errors'

// After the write succeeds HouseholdCreateModal refreshes /me/scope only; once
// the refreshed view includes the household book and its id, it closes and
// opens household Insights. A failed refresh keeps the modal open so Retry
// re-reads scope without repeating the write.
export function HouseholdCreateModal({ onClose }: { onClose: () => void }) {
  const [name, setName] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Once created, only the read may be retried.
  const [created, setCreated] = useState(false)
  const hydrate = useScopeStore((s) => s.hydrate)
  const navigate = useNavigate()

  const submit = async () => {
    setError(null)
    setSubmitting(true)
    try {
      if (!created) {
        await createHousehold(name.trim())
        setCreated(true)
      }
      await hydrate()
      const scope = useScopeStore.getState()
      if (scope.hydrated && scope.available.includes(SCOPE_HOUSEHOLD) && scope.householdId != null) {
        onClose()
        navigate('/h/insights')
        return
      }
      setError("Household created, but we couldn't refresh your books. Retry to check again.")
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <ModalShell title="Create a household" onClose={onClose} closeDisabled={submitting}>
      <div className="sheet-body space-y-3">
        <label className="block text-sm">
          <div className="mb-1 field-label">Household name</div>
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            disabled={created}
            placeholder="Smith Household"
            className="input w-full"
            autoFocus
          />
          <p className="mt-1 text-xs text-sub">
            You become the owner and can invite others from Members. To join someone else’s household, open the invite link they sent you.
          </p>
        </label>
        {error && <div role="alert" className="note note-error">{error}</div>}
      </div>
      <div className="sheet-foot">
        <button type="button" onClick={onClose} className="btn">Cancel</button>
        <button type="button" onClick={() => void submit()} disabled={submitting || !name.trim()} className="btn btn-primary">
          {submitting ? 'Creating…' : created ? 'Retry' : 'Create household'}
        </button>
      </div>
    </ModalShell>
  )
}
