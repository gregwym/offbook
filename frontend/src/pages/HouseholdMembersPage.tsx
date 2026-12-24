import { useEffect, useState } from 'react'
import { Check, Copy, Mail, Trash2, Users } from 'lucide-react'
import { DateDisplay } from '../components/DateDisplay'
import { ModalShell } from '../components/ModalShell'
import { TimeAgo } from '../components/TimeAgo'
import { createInvite, removeMember, updateMemberRole } from '../api/households'
import { useAuthStore } from '../store/authStore'
import { useHouseholdStore } from '../store/householdStore'
import { useScopeStore } from '../store/scopeStore'
import type { CreateInviteResult, HouseholdMember, HouseholdRole } from '../types/household'
import { errMsg } from '../lib/errors'

const ROLE_LABELS: Record<HouseholdRole, string> = {
  owner: 'Owner',
  contributor: 'Contributor',
  view_only: 'View-only',
}

const ROLE_STYLES: Record<HouseholdRole, string> = {
  owner: 'badge-accent',
  contributor: 'badge-gain',
  view_only: 'text-body',
}

export function HouseholdMembersPage() {
  const { householdId } = useScopeStore()
  const meID = useAuthStore((s) => s.user?.id ?? null)
  const { detail, loading, error, load, refresh, clearError } = useHouseholdStore()
  const [changeError, setChangeError] = useState<string | null>(null)
  const [inviting, setInviting] = useState(false)
  const [lastInvite, setLastInvite] = useState<CreateInviteResult | null>(null)
  const [busyUserID, setBusyUserID] = useState<number | null>(null)

  useEffect(() => {
    if (householdId != null) void load()
  }, [householdId, load])

  if (householdId == null) {
    return (
      <Section>
        <div className="text-center py-8">
          <Users size={28} className="mx-auto text-soft mb-2" />
          <h1 className="text-base font-medium text-ink">No household yet</h1>
          <p className="text-sm text-sub mt-1">
            Use the scope switcher in the sidebar to create or join a household.
          </p>
        </div>
      </Section>
    )
  }

  if (loading && !detail) {
    return <Section><div className="text-center text-sm text-soft py-6">Loading…</div></Section>
  }

  if (!detail) {
    return (
      <Section>
        <div className="text-sm text-loss px-5 py-3">{error || 'Household not found.'}</div>
      </Section>
    )
  }

  const isOwner = detail.role === 'owner'
  const { members } = detail

  const handleMintInvite = async (role: HouseholdRole) => {
    setLastInvite(await createInvite(role))
  }

  const change = async (member: HouseholdMember, write: () => Promise<unknown>) => {
    setBusyUserID(member.user_id)
    setChangeError(null)
    try {
      await write()
      await refresh()
    } catch (e) {
      setChangeError(errMsg(e))
    } finally {
      setBusyUserID(null)
    }
  }

  const handleRoleChange = async (member: HouseholdMember, role: HouseholdRole) => {
    if (role !== member.role) await change(member, () => updateMemberRole(member.user_id, role))
  }

  const handleRemove = async (member: HouseholdMember) => {
    if (!window.confirm(`Remove member #${member.user_id}? Their accounts stop counting here.`)) return
    await change(member, () => removeMember(member.user_id))
  }

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-semibold text-ink">{detail.household.name}</h1>
          <p className="mt-1 text-sm text-sub">
            {members.length} member{members.length === 1 ? '' : 's'}
          </p>
        </div>
        {isOwner && (
          <button
            type="button"
            onClick={() => {
              setInviting(true)
              setLastInvite(null)
            }}
            className="btn btn-primary"
          >
            <Mail size={16} /> Invite member
          </button>
        )}
      </div>

      {(error || changeError) && (
        <div className="note note-error flex items-start justify-between">
          <span>{changeError || error}</span>
          <button
            type="button"
            onClick={() => {
              setChangeError(null)
              clearError()
            }}
            className="ml-3 text-loss hover:text-loss"
          >
            ×
          </button>
        </div>
      )}

      <Section title="Members">
        <div className="divide-y divide-line">
          {members.map((m) => (
            <MemberRow
              key={m.id}
              member={m}
              isMe={m.user_id === meID}
              isOwnerOfHousehold={isOwner}
              busy={busyUserID === m.user_id}
              onRoleChange={handleRoleChange}
              onRemove={handleRemove}
            />
          ))}
        </div>
      </Section>

      {inviting && (
        <InviteModal
          onClose={() => {
            setInviting(false)
            setLastInvite(null)
          }}
          onMint={handleMintInvite}
          lastInvite={lastInvite}
        />
      )}
    </div>
  )
}

function MemberRow({
  member,
  isMe,
  isOwnerOfHousehold,
  busy,
  onRoleChange,
  onRemove,
}: {
  member: HouseholdMember
  isMe: boolean
  isOwnerOfHousehold: boolean
  busy: boolean
  onRoleChange: (m: HouseholdMember, role: HouseholdRole) => Promise<void>
  onRemove: (m: HouseholdMember) => Promise<void>
}) {
  // Owner controls only appear for non-self rows. The backend rejects
  // self-modification on these endpoints with `CANNOT_MODIFY_SELF`.
  const showControls = isOwnerOfHousehold && !isMe

  return (
    <div className="flex items-center justify-between px-5 py-3">
      <div className="min-w-0">
        <div className="flex items-center gap-2">
          <span className="font-medium text-ink truncate">User #{member.user_id}</span>
          {isMe && (
            <span className="badge">you</span>
          )}
        </div>
        <div className="mt-0.5 text-xs text-sub">
          Joined <DateDisplay value={member.joined_at.slice(0, 10)} />
        </div>
      </div>
      {showControls ? (
        <div className="flex items-center gap-2">
          <select
            value={member.role}
            disabled={busy}
            onChange={(e) => void onRoleChange(member, e.target.value as HouseholdRole)}
            className="input input-sm"
          >
            <option value="contributor">Contributor</option>
            <option value="view_only">View-only</option>
          </select>
          <button
            type="button"
            onClick={() => void onRemove(member)}
            disabled={busy}
            aria-label="Remove member"
            className="btn btn-sm"
          >
            <Trash2 size={14} />
          </button>
        </div>
      ) : (
        <RoleChip role={member.role} />
      )}
    </div>
  )
}

function Section({ title, children }: { title?: string; children: React.ReactNode }) {
  return (
    <section className="card">
      {title && (
        <header className="eyebrow border-b border-line px-5 py-2">
          {title}
        </header>
      )}
      {children}
    </section>
  )
}

function RoleChip({ role }: { role: HouseholdRole }) {
  return (
    <span className={['rounded-full px-2.5 py-1 text-xs font-medium', ROLE_STYLES[role]].join(' ')}>
      {ROLE_LABELS[role]}
    </span>
  )
}

function InviteModal({
  onClose,
  onMint,
  lastInvite,
}: {
  onClose: () => void
  onMint: (role: HouseholdRole) => Promise<void>
  lastInvite: CreateInviteResult | null
}) {
  const [role, setRole] = useState<HouseholdRole>('contributor')
  const [submitting, setSubmitting] = useState(false)
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const mint = async () => {
    setSubmitting(true)
    setError(null)
    try {
      await onMint(role)
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setSubmitting(false)
    }
  }

  const copyToken = async () => {
    if (!lastInvite?.token) return
    try {
      await navigator.clipboard.writeText(lastInvite.token)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } catch {
      // Clipboard API unavailable in non-secure contexts — manual select still works.
    }
  }

  return (
    <ModalShell title="Invite a member" onClose={onClose} closeDisabled={submitting}>
        <div className="sheet-body space-y-4">
          {!lastInvite && (
            <>
              <label className="block text-sm">
                <div className="font-medium text-body mb-1">Role</div>
                <select
                  value={role}
                  onChange={(e) => setRole(e.target.value as HouseholdRole)}
                  className="input w-full"
                >
                  <option value="contributor">Contributor (can add shared budgets/goals)</option>
                  <option value="view_only">View-only (read-only access)</option>
                </select>
              </label>
              <p className="text-xs text-sub">
                Mints a one-time token. Share it with the invitee — they accept on /signup (invite-only
                instances) or via the household-join modal in the scope picker.
              </p>
              {error && (
                <div className="note note-error">{error}</div>
              )}
            </>
          )}

          {lastInvite && (
            <div className="space-y-2">
              <div className="text-sm font-medium text-ink">Invite created!</div>
              <p className="text-xs text-sub">
                Share this token. Brand-new users sign up at /signup with it; existing users can
                accept via the household-join modal in the scope picker.
              </p>
              <div className="flex items-center gap-2">
                <code className="flex-1 rounded bg-muted px-2 py-1.5 font-mono text-xs text-ink break-all">
                  {lastInvite.token}
                </code>
                <button
                  type="button"
                  onClick={() => void copyToken()}
                  className="btn btn-sm"
                >
                  {copied ? <Check size={14} /> : <Copy size={14} />}
                  {copied ? 'Copied' : 'Copy'}
                </button>
              </div>
              <div className="text-[11px] text-soft">
                Expires <TimeAgo when={lastInvite.invite.expires_at} />.
              </div>
            </div>
          )}
        </div>
        <div className="sheet-foot">
          {!lastInvite && (
            <button
              type="button"
              onClick={() => void mint()}
              disabled={submitting}
              className="btn btn-primary"
            >
              {submitting ? 'Minting…' : 'Mint invite'}
            </button>
          )}
          <button
            type="button"
            onClick={onClose}
            className="btn"
          >
            {lastInvite ? 'Done' : 'Cancel'}
          </button>
        </div>
    </ModalShell>
  )
}
