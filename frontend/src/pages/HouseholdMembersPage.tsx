import { useEffect, useState } from 'react'
import { Check, Copy, UserPlus, UserRound, X } from 'lucide-react'
import { ConfirmDialog } from '../components/ConfirmDialog'
import { DateDisplay } from '../components/DateDisplay'
import { LoadFailed } from '../components/LoadFailed'
import { ModalShell } from '../components/ModalShell'
import { NoHousehold } from '../components/NoHousehold'
import { PageHeader } from '../components/PageHeader'
import { TimeAgo } from '../components/TimeAgo'
import { createInvite, removeMember, updateMemberRole } from '../api/households'
import { useFlash } from '../hooks/useFlash'
import { useAuthStore } from '../store/authStore'
import { useHouseholdStore } from '../store/householdStore'
import { useScopeStore } from '../store/scopeStore'
import type { CreateInviteResult, HouseholdMember, HouseholdRole } from '../types/household'
import { errMsg } from '../lib/errors'
import { Field } from '../components/Field'
import { inputClass } from '../components/fieldStyles'

const ROLE_LABELS: Record<HouseholdRole, string> = {
  owner: 'Owner',
  contributor: 'Contributor',
  view_only: 'View only',
}

export function HouseholdMembersPage() {
  const { householdId } = useScopeStore()
  const meID = useAuthStore((s) => s.user?.id ?? null)
  const { detail, error, load, refresh, clearError } = useHouseholdStore()
  const [changeError, setChangeError] = useState<string | null>(null)
  const [inviting, setInviting] = useState(false)
  const [removing, setRemoving] = useState<HouseholdMember | null>(null)
  const [busyUserID, setBusyUserID] = useState<number | null>(null)

  useEffect(() => {
    if (householdId != null) void load()
  }, [householdId, load])

  if (householdId == null) return <NoHousehold />
  if (!detail) return error ? <LoadFailed what="your household" retry={() => void load()} /> : <p className="empty">Loading…</p>

  const isOwner = detail.role === 'owner'

  const changeRole = async (member: HouseholdMember, role: HouseholdRole) => {
    if (role === member.role) return
    setBusyUserID(member.user_id)
    setChangeError(null)
    try {
      await updateMemberRole(member.user_id, role)
      await refresh()
    } catch (e) {
      setChangeError(errMsg(e))
    } finally {
      setBusyUserID(null)
    }
  }

  return (
    <div className="max-w-3xl">
      <PageHeader title="Members" sub={detail.household.name}>
        {isOwner && (
          <button type="button" onClick={() => setInviting(true)} className="btn btn-primary">
            <UserPlus size={16} /> Invite member
          </button>
        )}
      </PageHeader>

      {(error || changeError) && (
        <div role="alert" className="note note-error mb-4 flex items-start justify-between gap-3">
          <span>{changeError || error}</span>
          <button type="button" onClick={() => { setChangeError(null); clearError() }} className="font-medium underline">Dismiss</button>
        </div>
      )}

      <ul aria-label="Members" className="card">
        {detail.members.map((m) => (
          <li key={m.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-line px-3.5 py-3 first:border-t-0 md:px-5">
            <span aria-hidden="true" className="grid size-10 shrink-0 place-items-center rounded-full bg-tint text-accent"><UserRound size={18} /></span>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <span className="truncate font-semibold text-ink">User #{m.user_id}</span>
                {m.user_id === meID && <span className="badge">You</span>}
              </div>
              <div className="text-xs text-sub">Joined <DateDisplay value={m.joined_at} /></div>
            </div>
            {/* The API refuses changes to one's own membership. */}
            {isOwner && m.user_id !== meID ? (
              <div className="flex items-center gap-1">
                <select
                  aria-label={`Role of User #${m.user_id}`}
                  value={m.role}
                  disabled={busyUserID === m.user_id}
                  onChange={(e) => void changeRole(m, e.target.value as HouseholdRole)}
                  className="input input-sm"
                >
                  <option value="contributor">{ROLE_LABELS.contributor}</option>
                  <option value="view_only">{ROLE_LABELS.view_only}</option>
                </select>
                <button type="button" onClick={() => setRemoving(m)} disabled={busyUserID === m.user_id} aria-label={`Remove User #${m.user_id}`} title="Remove" className="icon-btn hover:text-loss!">
                  <X size={17} />
                </button>
              </div>
            ) : (
              <span className={`badge ${m.role === 'owner' ? 'badge-accent' : ''}`}>{ROLE_LABELS[m.role]}</span>
            )}
          </li>
        ))}
      </ul>

      {removing && (
        <ConfirmDialog
          title="Remove this member?"
          sub={`User #${removing.user_id}`}
          action="Remove"
          onConfirm={async () => {
            await removeMember(removing.user_id)
            await refresh()
          }}
          onClose={() => setRemoving(null)}
        >
          Their accounts stop counting here. Coming back takes a new invite.
        </ConfirmDialog>
      )}
      {inviting && <InviteModal onClose={() => setInviting(false)} />}
    </div>
  )
}

function InviteModal({ onClose }: { onClose: () => void }) {
  const [role, setRole] = useState<HouseholdRole>('contributor')
  const [invite, setInvite] = useState<CreateInviteResult | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [copied, showCopied] = useFlash<boolean>(1500)
  const [error, setError] = useState<string | null>(null)

  const create = async () => {
    setSubmitting(true)
    setError(null)
    try {
      setInvite(await createInvite(role))
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setSubmitting(false)
    }
  }

  const copy = async () => {
    if (!invite) return
    try {
      await navigator.clipboard.writeText(invite.token)
      showCopied(true)
    } catch {
      // Clipboard API unavailable in non-secure contexts — manual select still works.
    }
  }

  return (
    <ModalShell title="Invite a member" onClose={onClose} closeDisabled={submitting}>
      <div className="sheet-body space-y-4">
        {invite ? (
          <>
            <Field label="Invite token" plain>
              <div className="flex items-center gap-2">
                <code className="inset min-w-0 flex-1 font-mono text-xs text-ink break-all">{invite.token}</code>
                <button type="button" onClick={() => void copy()} className="btn">
                  {copied ? <Check size={15} /> : <Copy size={15} />} {copied ? 'Copied' : 'Copy'}
                </button>
              </div>
            </Field>
            <p className="text-sub">
              Send it to the person you’re inviting. Someone new enters it when they sign up; someone who already
              uses Offbook picks “Create or join a household” in the book switcher. It works once and expires{' '}
              <TimeAgo when={invite.invite.expires_at} />.
            </p>
          </>
        ) : (
          <Field label="Role">
            <select value={role} onChange={(e) => setRole(e.target.value as HouseholdRole)} className={inputClass}>
              <option value="contributor">Contributor: can add shared budgets and goals</option>
              <option value="view_only">View only: can look but not change</option>
            </select>
          </Field>
        )}
        {error && <p role="alert" className="note note-error">{error}</p>}
      </div>
      <div className="sheet-foot">
        <button type="button" onClick={onClose} disabled={submitting} className="btn">{invite ? 'Done' : 'Cancel'}</button>
        {!invite && <button type="button" onClick={() => void create()} disabled={submitting} className="btn btn-primary">{submitting ? 'Creating…' : 'Create invite'}</button>}
      </div>
    </ModalShell>
  )
}
