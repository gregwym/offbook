import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { DoorOpen, Plus, Trash2 } from 'lucide-react'
import { CardHeader } from '../CardHeader'
import { ConfirmDialog } from '../ConfirmDialog'
import { HouseholdCreateModal } from '../HouseholdCreateModal'
import { Field } from '../Field'
import { LoadFailed } from '../LoadFailed'
import { NoHousehold } from '../NoHousehold'
import { VisibilityMenu } from '../VisibilityMenu'
import { VISIBILITY_LABEL, VISIBILITY_OPTIONS } from '../../lib/shareVisibility'
import { listHouseholdAccountShares, setAccountShare, type AccountShareVisibility, type AccountVisibilityRow } from '../../api/accountShares'
import { describeError } from '../../lib/errors'
import { accountTypeLabel } from '../../types/account'
import { transferOwner } from '../../api/households'
import { useAuthStore } from '../../store/authStore'
import { useHouseholdStore } from '../../store/householdStore'
import { useScopeStore } from '../../store/scopeStore'

const ROLES = { owner: 'the owner', contributor: 'a contributor', view_only: 'view-only' }

export function HouseholdSection() {
  const { householdId } = useScopeStore()
  const hydrateScope = useScopeStore((s) => s.hydrate)
  const meID = useAuthStore((s) => s.user?.id ?? null)
  const { detail, error, load, rename, leave, remove, clearError } = useHouseholdStore()
  const navigate = useNavigate()
  // null shows the saved name; typing overrides it until it is saved.
  const [nameEdit, setNameEdit] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [asking, setAsking] = useState<'exit' | 'transfer' | null>(null)
  const [creating, setCreating] = useState(false)
  const [transferTarget, setTransferTarget] = useState<number | ''>('')

  useEffect(() => {
    if (householdId != null) void load()
  }, [householdId, load])

  if (householdId == null) {
    return (
      <div>
        <NoHousehold />
        <div className="mt-4">
          <button type="button" onClick={() => setCreating(true)} className="btn btn-primary">
            <Plus size={16} /> Create a household
          </button>
        </div>
        {creating && <HouseholdCreateModal onClose={() => setCreating(false)} />}
      </div>
    )
  }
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
      <div className="space-y-4">
        {error && !asking && (
          <div role="alert" className="note note-error flex items-start justify-between gap-3">
            <span>{error}</span>
            <button type="button" onClick={clearError} className="font-medium underline">Dismiss</button>
          </div>
        )}

        <section aria-label="Profile" className="card card-pad">
          <CardHeader title={detail.household.name} />
          <p className="mt-1 text-[0.8125rem] text-sub">You are {ROLES[detail.role]}.{!isOwner && ' Only the owner can rename the household.'}</p>
          <form className="mt-3 flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); void save() }}>
            <Field label="Name" className="block min-w-48 flex-1">
              <input type="text" disabled={!isOwner} value={name} onChange={(e) => setNameEdit(e.target.value)} className="input w-full" />
            </Field>
            {isOwner && <button type="submit" disabled={!dirty || saving} className="btn btn-primary">{saving ? 'Saving…' : 'Save changes'}</button>}
          </form>
        </section>

        <AccountSharingSection key={detail.household.id} householdID={detail.household.id} />

        {isOwner && (
          <section aria-label="Ownership" className="card card-pad">
            <CardHeader title="Ownership" />
            {others.length === 0 ? (
              <p className="mt-1 text-sub">To hand the household over, invite someone from <Link to="/settings/members" className="link">Members</Link> first.</p>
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
            await load()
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

type ShareRow = AccountVisibilityRow & { saving?: boolean; error?: string; stale?: boolean }

function savedError(err: unknown): { error?: string; stale?: boolean } {
  const message = describeError(err).message.toLowerCase()
  if (message.includes('refresh')) return { stale: true }
  return { error: 'Not saved. Try again.' }
}

// AccountSharingSection is the one table where a member chooses what the
// household sees of each of their own accounts, one row at a time or all at
// once. Rows keep the level the server has when a save fails and say why.
function AccountSharingSection({ householdID }: { householdID: number }) {
  const [rows, setRows] = useState<ShareRow[] | null>(null)
  const [loadError, setLoadError] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [bulkTarget, setBulkTarget] = useState<AccountShareVisibility>('reports_only')
  const [bulkBusy, setBulkBusy] = useState(false)
  const [bulkSummary, setBulkSummary] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    listHouseholdAccountShares().then(
      (list) => { if (!cancelled) { setRows(list.map((row) => ({ ...row }))); setLoadError(false) } },
      () => { if (!cancelled) setLoadError(true) },
    )
    return () => { cancelled = true }
  }, [householdID, attempt])

  const retry = () => {
    setRows(null)
    setLoadError(false)
    setAttempt((n) => n + 1)
  }

  const changeOne = async (accountID: number, next: AccountShareVisibility) => {
    const row = rows?.find((r) => r.account_id === accountID)
    if (!row || row.saving || row.visibility === next) return
    const previous = row.visibility
    setRows((current) => current?.map((r) => r.account_id === accountID
      ? { ...r, visibility: next, saving: true, error: undefined, stale: false } : r) ?? current)
    try {
      await setAccountShare(accountID, householdID, next)
      setRows((current) => current?.map((r) => r.account_id === accountID ? { ...r, saving: false } : r) ?? current)
    } catch (err) {
      const failed = savedError(err)
      setRows((current) => current?.map((r) => r.account_id === accountID
        ? { ...r, visibility: previous, saving: false, error: failed.error, stale: failed.stale } : r) ?? current)
    }
  }

  const applyToAll = async () => {
    if (!rows || bulkBusy) return
    const snapshot = rows
    const targets = snapshot.filter((r) => !r.saving && r.visibility !== bulkTarget)
    if (targets.length === 0) {
      setBulkSummary(`Every account is already ${VISIBILITY_LABEL[bulkTarget]}.`)
      return
    }
    const previous = new Map(snapshot.map((r) => [r.account_id, r.visibility]))
    setBulkBusy(true)
    setBulkSummary(null)
    setRows((current) => current?.map((r) => previous.has(r.account_id) && r.visibility !== bulkTarget
      ? { ...r, visibility: bulkTarget, saving: true, error: undefined, stale: false } : r) ?? current)
    let failed = 0
    await Promise.all(targets.map(async (target) => {
      const accountID = target.account_id
      const before = previous.get(accountID)!
      try {
        await setAccountShare(accountID, householdID, bulkTarget)
        setRows((current) => current?.map((r) => r.account_id === accountID ? { ...r, saving: false } : r) ?? current)
      } catch (err) {
        failed++
        const problem = savedError(err)
        setRows((current) => current?.map((r) => r.account_id === accountID
          ? { ...r, visibility: before, saving: false, error: problem.error, stale: problem.stale } : r) ?? current)
      }
    }))
    setBulkBusy(false)
    const changed = targets.length - failed
    setBulkSummary(failed > 0
      ? `Set ${changed} of ${targets.length} accounts to ${VISIBILITY_LABEL[bulkTarget]}. ${failed} failed and kept the previous level.`
      : `Set ${changed} account${changed === 1 ? '' : 's'} to ${VISIBILITY_LABEL[bulkTarget]}.`)
  }

  return (
    <section aria-label="Account sharing" className="card card-pad">
      <CardHeader title="What your household sees" />
      <p className="mt-1 text-[0.8125rem] text-sub">
        Choose which of your accounts count in household reports and which ones household members can see in full.
        New accounts start as Not shared. Only your own accounts are listed here.
      </p>
      {loadError && <LoadFailed what="your account sharing" retry={retry} />}
      {!loadError && rows === null && <p className="empty" role="status">Loading…</p>}
      {rows && rows.length === 0 && (
        <p className="empty">You have no accounts yet. Add one first to choose what your household sees.</p>
      )}
      {rows && rows.length > 0 && (
        <>
          <div className="mt-4 flex flex-wrap items-center gap-2">
            <label className="flex flex-wrap items-center gap-2 text-xs text-sub">
              Set all my accounts to
              <select
                aria-label="Set all accounts to"
                value={bulkTarget}
                disabled={bulkBusy}
                onChange={(e) => setBulkTarget(e.target.value as AccountShareVisibility)}
                className="input input-sm"
              >
                {VISIBILITY_OPTIONS.map((option) => (
                  <option key={option.value} value={option.value}>{option.label}</option>
                ))}
              </select>
            </label>
            <button type="button" className="btn btn-sm" disabled={bulkBusy} onClick={() => void applyToAll()}>
              {bulkBusy ? 'Saving…' : 'Apply to all accounts'}
            </button>
          </div>
          {bulkSummary && <p role="status" className="mt-2 text-xs text-sub">{bulkSummary}</p>}
          <div className="mt-4 overflow-x-auto">
            <table aria-label="Account sharing" className="w-full text-sm">
              <thead>
                <tr className="text-left text-xs text-sub">
                  <th scope="col" className="pb-2 pr-3 font-medium">Account</th>
                  <th scope="col" className="pb-2 text-right font-medium">Household sees</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={row.account_id} className="border-t border-line align-top">
                    <th scope="row" className="py-2.5 pr-3 text-left font-medium text-ink">
                      <span className="block wrap-anywhere">{row.name}</span>
                      <span className="block text-xs font-normal text-sub">{accountTypeLabel(row.account_type)}</span>
                    </th>
                    <td className="py-2.5 text-right">
                      <span className="inline-flex flex-col items-end gap-1">
                        <VisibilityMenu
                          value={row.visibility}
                          busy={row.saving}
                          disabled={bulkBusy && !row.saving}
                          menuLabel={`Household visibility for ${row.name}`}
                          triggerLabel={`Household visibility for ${row.name}: ${VISIBILITY_LABEL[row.visibility]}`}
                          onChange={(next) => void changeOne(row.account_id, next)}
                        />
                        {row.error && <span role="alert" className="text-xs text-loss">{row.error}</span>}
                        {row.stale && <span role="alert" className="max-w-56 text-xs text-loss">Sharing options changed. Refresh the page, then choose again.</span>}
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </section>
  )
}
