import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Home, Mail } from 'lucide-react'
import { acceptInvite, createHousehold } from '../api/households'
import { ModalShell } from './ModalShell'
import { useScopeStore } from '../store/scopeStore'
import { SCOPE_HOUSEHOLD } from '../types/scope'
import { errMsg } from '../lib/errors'

type Mode = 'create' | 'join'

// HouseholdJoinModal handles both "create a household" and "accept an
// invite". After the write succeeds it refreshes /me/scope only; once the
// refreshed view includes the household book and its id, it closes and
// opens household Insights. A failed refresh keeps the modal open so Retry
// re-reads scope without repeating the write.
export function HouseholdJoinModal({ onClose }: { onClose: () => void }) {
  const [mode, setMode] = useState<Mode>('create')
  const [name, setName] = useState('')
  const [token, setToken] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Set once the create/accept write succeeds. From then on only the read
  // refresh may be retried; the original submit button is no longer shown.
  const [savedMode, setSavedMode] = useState<Mode | null>(null)
  const [refreshError, setRefreshError] = useState<string | null>(null)
  const hydrate = useScopeStore((s) => s.hydrate)
  const navigate = useNavigate()

  const refreshConfirmedHousehold = async (): Promise<boolean> => {
    await hydrate()
    const scope = useScopeStore.getState()
    return (
      scope.hydrated &&
      scope.available.includes(SCOPE_HOUSEHOLD) &&
      scope.householdId != null
    )
  }

  const finishJoin = () => {
    onClose()
    navigate('/h/insights')
  }

  const refreshFailure = (saved: Mode) =>
    `${saved === 'join' ? 'Invite accepted' : 'Household created'}, but we couldn't refresh your books. Retry to check again.`

  const submit = async () => {
    if (submitting || savedMode) return
    setError(null)
    if (mode === 'create' && !name.trim()) {
      setError('Name is required')
      return
    }
    if (mode === 'join' && !token.trim()) {
      setError('Invite token is required')
      return
    }
    const submittedMode = mode
    setSubmitting(true)
    try {
      if (submittedMode === 'create') {
        await createHousehold(name.trim())
      } else {
        await acceptInvite(token.trim())
      }
    } catch (err) {
      setError(errMsg(err))
      setSubmitting(false)
      return
    }
    setSavedMode(submittedMode)
    try {
      if (await refreshConfirmedHousehold()) {
        finishJoin()
      } else {
        setRefreshError(refreshFailure(submittedMode))
      }
    } finally {
      setSubmitting(false)
    }
  }

  const retryRefresh = async () => {
    if (submitting || !savedMode) return
    setRefreshError(null)
    setSubmitting(true)
    try {
      if (await refreshConfirmedHousehold()) {
        finishJoin()
      } else {
        setRefreshError(refreshFailure(savedMode))
      }
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <ModalShell title="Join a household" onClose={onClose} closeDisabled={submitting}>
        <div className="tabbar px-6">
          <button
            type="button"
            onClick={() => setMode('create')}
            disabled={savedMode !== null}
            aria-pressed={mode === 'create'}
          >
            <Home size={14} /> Create
          </button>
          <button
            type="button"
            onClick={() => setMode('join')}
            disabled={savedMode !== null}
            aria-pressed={mode === 'join'}
          >
            <Mail size={14} /> Accept invite
          </button>
        </div>

        <div className="sheet-body space-y-3">
          {mode === 'create' && (
            <label className="block text-sm">
              <div className="font-medium text-body mb-1">Household name</div>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                disabled={savedMode !== null}
                placeholder="Smith Household"
                className="input w-full"
                autoFocus
              />
              <p className="mt-1 text-xs text-sub">
                You become the owner. You can invite other members afterwards from{' '}
                <code>/h/members</code>.
              </p>
            </label>
          )}

          {mode === 'join' && (
            <label className="block text-sm">
              <div className="font-medium text-body mb-1">Invite token</div>
              <input
                type="text"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                disabled={savedMode !== null}
                placeholder="Paste the token your admin shared"
                className="input input-sm w-full font-mono"
                autoFocus
              />
              <p className="mt-1 text-xs text-sub">
                Tokens expire after 7 days. If yours is expired, ask the owner to mint a new one.
              </p>
            </label>
          )}

          {error && (
            <div role="alert" className="note note-error">
              {error}
            </div>
          )}

          {refreshError && (
            <div role="alert" className="note note-error">
              {refreshError}
            </div>
          )}
        </div>

        <div className="sheet-foot">
          <button
            type="button"
            onClick={onClose}
            className="btn"
          >
            Cancel
          </button>
          {refreshError ? (
            <button
              type="button"
              onClick={() => void retryRefresh()}
              disabled={submitting}
              className="btn btn-primary"
            >
              {submitting ? 'Joining…' : 'Retry'}
            </button>
          ) : (
            <button
              type="button"
              onClick={() => void submit()}
              disabled={submitting || (mode === 'create' ? !name.trim() : !token.trim())}
              className="btn btn-primary"
            >
              {submitting ? 'Joining…' : mode === 'create' ? 'Create household' : 'Accept invite'}
            </button>
          )}
        </div>
    </ModalShell>
  )
}
