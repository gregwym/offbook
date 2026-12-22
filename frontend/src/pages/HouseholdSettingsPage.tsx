import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Building2, DoorOpen, Trash2, UserCog } from 'lucide-react'
import { transferOwner } from '../api/households'
import { useAuthStore } from '../store/authStore'
import { useHouseholdStore } from '../store/householdStore'
import { useScopeStore } from '../store/scopeStore'
import { errMsg } from '../lib/errors'

export function HouseholdSettingsPage() {
  const { householdId } = useScopeStore()
  const hydrateScope = useScopeStore((s) => s.hydrate)
  const meID = useAuthStore((s) => s.user?.id ?? null)
  const { detail, loading, error, load, refresh, rename, leave, remove, clearError } = useHouseholdStore()
  const navigate = useNavigate()
  // null shows the saved name; typing overrides it until it is saved.
  const [nameEdit, setNameEdit] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [leaving, setLeaving] = useState(false)
  const [transferTarget, setTransferTarget] = useState<number | ''>('')
  const [transferring, setTransferring] = useState(false)
  const [transferError, setTransferError] = useState<string | null>(null)

  useEffect(() => {
    if (householdId != null) void load(householdId)
  }, [householdId, load])

  if (householdId == null) {
    return (
      <div className="rounded-lg border border-gray-200 bg-surface p-8 text-center">
        <Building2 size={28} className="mx-auto text-gray-300 mb-2" />
        <h1 className="text-base font-medium text-gray-900">No household yet</h1>
        <p className="text-sm text-gray-500 mt-1">
          Use the scope switcher in the sidebar to create or join a household.
        </p>
      </div>
    )
  }

  if (loading && !detail) {
    return <div className="text-center text-sm text-gray-400 py-6">Loading…</div>
  }

  if (!detail) {
    return <div className="text-sm text-red-600">{error || 'Household not found.'}</div>
  }

  const isOwner = detail.role === 'owner'
  const ExitIcon = isOwner ? Trash2 : DoorOpen
  const exitLabel = isOwner ? 'Delete household' : 'Leave household'
  const others = detail.members.filter((m) => m.user_id !== meID)
  const name = nameEdit ?? detail.household.name
  const dirty = name.trim() !== '' && name.trim() !== detail.household.name

  // The store shows why a change was refused; the page stays as it is.
  const save = async () => {
    setSaving(true)
    try {
      await rename(householdId, name.trim())
      setNameEdit(null)
    } catch {
      // shown above
    } finally {
      setSaving(false)
    }
  }

  // Leaving and deleting both end this household for the user, so the page
  // goes back to their own books.
  const handleExit = async () => {
    const question = isOwner
      ? `Delete "${detail.household.name}"? Its shared budgets and goals are deleted for everyone. Nobody's accounts or transactions change.`
      : `Leave "${detail.household.name}"? Your accounts stop counting here, and coming back takes a new invite.`
    if (!window.confirm(question)) return
    setLeaving(true)
    try {
      await (isOwner ? remove : leave)(householdId)
      await hydrateScope()
      navigate('/insights', { replace: true })
    } catch {
      // shown above
    } finally {
      setLeaving(false)
    }
  }

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold text-gray-900">Household settings</h1>
        <p className="mt-1 text-sm text-gray-500">
          {detail.household.name} · you are <strong>{detail.role.replace('_', '-')}</strong>
        </p>
      </div>

      {error && (
        <div className="flex items-start justify-between rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          <span>{error}</span>
          <button type="button" onClick={clearError} className="ml-3 text-red-600 hover:text-red-800">×</button>
        </div>
      )}

      <section className="rounded-lg border border-gray-200 bg-surface">
        <header className="flex items-center gap-2 border-b border-gray-200 px-5 py-3">
          <Building2 size={16} className="text-gray-500" />
          <h2 className="text-base font-medium text-gray-900">Profile</h2>
        </header>
        <div className="px-5 py-4 space-y-4">
          <label className="block text-sm">
            <div className="font-medium text-gray-700 mb-1">Name</div>
            <input
              type="text"
              disabled={!isOwner}
              value={name}
              onChange={(e) => setNameEdit(e.target.value)}
              className="w-full max-w-md rounded-md border border-gray-300 px-3 py-1.5 text-sm focus:border-indigo-500 focus:outline-none disabled:bg-gray-50 disabled:text-gray-500"
            />
          </label>
          {isOwner && (
            <div className="flex justify-end">
              <button
                type="button"
                disabled={!dirty || saving}
                onClick={() => void save()}
                className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-40"
              >
                {saving ? 'Saving…' : 'Save changes'}
              </button>
            </div>
          )}
        </div>
      </section>

      {isOwner && (
        <section className="rounded-lg border border-gray-200 bg-surface">
          <header className="flex items-center gap-2 border-b border-gray-200 px-5 py-3">
            <UserCog size={16} className="text-gray-500" />
            <h2 className="text-base font-medium text-gray-900">Ownership</h2>
          </header>
          <div className="px-5 py-4 space-y-2">
            {others.length === 0 ? (
              <p className="text-xs text-gray-500">
                Transfer ownership requires at least one other member. Invite someone first
                from the Members page.
              </p>
            ) : (
              <>
                <div className="flex flex-col items-start gap-2 sm:flex-row sm:items-center">
                  <select
                    value={transferTarget === '' ? '' : String(transferTarget)}
                    onChange={(e) =>
                      setTransferTarget(e.target.value === '' ? '' : Number.parseInt(e.target.value, 10))
                    }
                    disabled={transferring}
                    className="w-full min-w-0 max-w-xs rounded-md border border-gray-300 px-3 py-1.5 text-sm focus:border-indigo-500 focus:outline-none disabled:opacity-50 sm:flex-1"
                  >
                    <option value="">Transfer ownership to…</option>
                    {others.map((m) => (
                      <option key={m.user_id} value={m.user_id}>
                        User #{m.user_id} · {m.role}
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    disabled={transferring || transferTarget === ''}
                    onClick={async () => {
                      if (transferTarget === '' || householdId == null) return
                      if (
                        !window.confirm(
                          `Transfer ownership to user #${transferTarget}? You become a contributor; ` +
                            `they become owner immediately.`,
                        )
                      )
                        return
                      setTransferring(true)
                      setTransferError(null)
                      try {
                        await transferOwner(householdId, transferTarget)
                        // The page follows the new role: no owner controls.
                        await refresh(householdId)
                        setTransferTarget('')
                      } catch (e) {
                        setTransferError(errMsg(e))
                      } finally {
                        setTransferring(false)
                      }
                    }}
                    className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-40"
                  >
                    {transferring ? 'Transferring…' : 'Transfer'}
                  </button>
                </div>
                {transferError && (
                  <div className="rounded-md border border-red-200 bg-red-50 px-3 py-2 text-xs text-red-700">
                    {transferError}
                  </div>
                )}
                <p className="text-xs text-gray-500">
                  The new owner can invite and remove members and rename the household; you keep
                  contributor access until you leave or are removed.
                </p>
              </>
            )}
          </div>
        </section>
      )}

      <section className="rounded-lg border border-red-200 bg-surface">
        <header className="flex items-center gap-2 border-b border-red-200 px-5 py-3">
          <ExitIcon size={16} className="text-red-600" />
          <h2 className="text-base font-medium text-red-700">{exitLabel}</h2>
        </header>
        <div className="px-5 py-4">
          <p className="text-sm text-gray-600">
            {isOwner
              ? 'Shared budgets and goals are deleted for everyone; accounts and transactions stay with the person who owns them. To leave without deleting it, transfer ownership first.'
              : 'Your accounts stop counting in household totals right away. Everything in your own books stays.'}
          </p>
          <button
            type="button"
            onClick={() => void handleExit()}
            disabled={leaving}
            className="mt-3 inline-flex items-center gap-2 rounded-md border border-red-300 bg-surface px-3 py-1.5 text-sm font-medium text-red-700 hover:bg-red-50 disabled:opacity-50"
          >
            <ExitIcon size={14} />
            {leaving ? 'Working…' : exitLabel}
          </button>
        </div>
      </section>
    </div>
  )
}
