import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { DoorOpen, Trash2 } from 'lucide-react'
import { CardHeader } from '../components/CardHeader'
import { ConfirmDialog } from '../components/ConfirmDialog'
import { Field } from '../components/Field'
import { LoadFailed } from '../components/LoadFailed'
import { NoHousehold } from '../components/NoHousehold'
import { PageHeader } from '../components/PageHeader'
import { transferOwner } from '../api/households'
import { useAuthStore } from '../store/authStore'
import { useHouseholdStore } from '../store/householdStore'
import { useScopeStore } from '../store/scopeStore'

const ROLES = { owner: 'the owner', contributor: 'a contributor', view_only: 'view-only' }

export function HouseholdSettingsPage() {
  const { householdId } = useScopeStore()
  const hydrateScope = useScopeStore((s) => s.hydrate)
  const meID = useAuthStore((s) => s.user?.id ?? null)
  const { detail, error, load, refresh, rename, leave, remove, clearError } = useHouseholdStore()
  const navigate = useNavigate()
  // null shows the saved name; typing overrides it until it is saved.
  const [nameEdit, setNameEdit] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [asking, setAsking] = useState<'exit' | 'transfer' | null>(null)
  const [transferTarget, setTransferTarget] = useState<number | ''>('')

  useEffect(() => {
    if (householdId != null) void load()
  }, [householdId, load])

  if (householdId == null) return <NoHousehold />
  if (!detail) return error ? <LoadFailed what="your household" retry={() => void load()} /> : <p className="empty">Loading…</p>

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
      await rename(name.trim())
      setNameEdit(null)
    } catch {
      // shown above
    } finally {
      setSaving(false)
    }
  }

  // Leaving and deleting both end this household for the user, so the page
  // goes back to their own books.
  const exit = async () => {
    await (isOwner ? remove : leave)(detail.household.id)
    await hydrateScope()
    navigate('/insights', { replace: true })
  }

  return (
    <div>
      <PageHeader title="Household settings" sub={`${detail.household.name} · You are ${ROLES[detail.role]}`} />
      <div className="max-w-3xl space-y-4">
        {error && !asking && (
          <div role="alert" className="note note-error flex items-start justify-between gap-3">
            <span>{error}</span>
            <button type="button" onClick={clearError} className="font-medium underline">Dismiss</button>
          </div>
        )}

        <section aria-label="Profile" className="card card-pad">
          <CardHeader title="Profile" />
          <form className="mt-3 flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); void save() }}>
            <Field label="Name" className="block min-w-48 flex-1">
              <input type="text" disabled={!isOwner} value={name} onChange={(e) => setNameEdit(e.target.value)} className="input w-full" />
            </Field>
            {isOwner && <button type="submit" disabled={!dirty || saving} className="btn btn-primary">{saving ? 'Saving…' : 'Save changes'}</button>}
          </form>
        </section>

        {isOwner && (
          <section aria-label="Ownership" className="card card-pad">
            <CardHeader title="Ownership" />
            {others.length === 0 ? (
              <p className="mt-1 text-sub">To hand the household over, invite someone from Members first.</p>
            ) : (
              <>
                <p className="mt-1 text-[0.8125rem] text-sub">The new owner invites and removes members and can rename the household. You stay as a contributor.</p>
                <div className="mt-3 flex flex-wrap gap-2">
                  <select
                    aria-label="New owner"
                    value={transferTarget}
                    onChange={(e) => setTransferTarget(e.target.value === '' ? '' : Number(e.target.value))}
                    className="input min-w-48 flex-1"
                  >
                    <option value="">Transfer ownership to…</option>
                    {others.map((m) => <option key={m.user_id} value={m.user_id}>User #{m.user_id}</option>)}
                  </select>
                  <button type="button" disabled={transferTarget === ''} onClick={() => setAsking('transfer')} className="btn">Transfer</button>
                </div>
              </>
            )}
          </section>
        )}

        <section aria-label={exitLabel} className="card card-pad">
          <CardHeader title={exitLabel} />
          <p className="mt-1 text-[0.8125rem] text-sub">
            {isOwner
              ? 'Shared budgets and goals are deleted for everyone; accounts and transactions stay with the person who owns them. To leave without deleting it, transfer ownership first.'
              : 'Your accounts stop counting in household totals right away. Everything in your own books stays.'}
          </p>
          <button type="button" onClick={() => setAsking('exit')} className="btn btn-quiet-danger mt-4">
            <ExitIcon size={15} /> {exitLabel}
          </button>
        </section>
      </div>

      {asking === 'exit' && (
        <ConfirmDialog
          title={isOwner ? 'Delete this household?' : 'Leave this household?'}
          sub={detail.household.name}
          action={exitLabel}
          onConfirm={exit}
          onClose={() => setAsking(null)}
        >
          {isOwner
            ? 'Its shared budgets and goals are deleted for everyone. Nobody’s accounts or transactions change.'
            : 'Your accounts stop counting here, and coming back takes a new invite.'}
        </ConfirmDialog>
      )}
      {asking === 'transfer' && transferTarget !== '' && (
        <ConfirmDialog
          title="Transfer ownership?"
          sub={detail.household.name}
          action="Transfer"
          onConfirm={async () => {
            await transferOwner(transferTarget)
            // The page follows the new role: no owner controls.
            await refresh()
            setTransferTarget('')
          }}
          onClose={() => setAsking(null)}
        >
          User #{transferTarget} becomes the owner right away, and you become a contributor.
        </ConfirmDialog>
      )}
    </div>
  )
}
