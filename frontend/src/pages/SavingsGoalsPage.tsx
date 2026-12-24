// SavingsGoalsPage — scope-agnostic per v6 IA. Served at both `/savings-goals`
// (personal) and `/h/goals` (household); useScopedGoals reads the active book
// and says whether this member may change it. Only personal goals link an
// account.
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { ChevronDown, Coins, History, Pencil, PiggyBank, Plus, Trash2 } from 'lucide-react'
import { AmountDisplay } from '../components/AmountDisplay'
import { useScopedGoals, type GoalInput } from '../hooks/useScopedGoals'
import { useAccountsStore } from '../store/accountsStore'
import type { Account } from '../types/account'
import { ModalShell } from '../components/ModalShell'
import { GoalHistory } from '../components/GoalHistory'
import type { GoalContribution, SavingsGoal } from '../types/savingsGoal'
import { errMsg } from '../lib/errors'
import { Field } from '../components/Field'
import { inputClass } from '../components/fieldStyles'

export function SavingsGoalsPage() {
  const {
    scope,
    rows,
    loading,
    error,
    canMutate,
    householdMissing,
    create,
    update,
    remove,
    contribute,
    history,
    clearError,
  } = useScopedGoals()
  const { accounts, fetch: fetchAccounts } = useAccountsStore()
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<SavingsGoal | null>(null)
  const [contributing, setContributing] = useState<SavingsGoal | null>(null)
  const [rowError, setRowError] = useState<string | null>(null)

  const isHousehold = scope === 'household'

  useEffect(() => {
    // Linked accounts are a personal-scope affordance only.
    if (!isHousehold) void fetchAccounts()
  }, [isHousehold, fetchAccounts])

  const accountsById = useMemo(() => {
    const m = new Map<number, Account>()
    for (const a of accounts) m.set(a.id, a)
    return m
  }, [accounts])

  if (householdMissing) {
    return (
      <div className="card p-8 text-center">
        <PiggyBank size={28} className="mx-auto text-soft mb-2" />
        <h1 className="text-base font-medium text-ink">No household yet</h1>
        <p className="text-sm text-sub mt-1">
          Use the scope switcher in the sidebar to create or join a household.
        </p>
      </div>
    )
  }

  return (
    <div>
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-semibold text-ink">
            {isHousehold ? 'Shared goals' : 'Savings goals'}
          </h1>
          <p className="mt-1 text-sm text-sub">
            {isHousehold
              ? 'Household-wide savings targets. Contributions add to a single total.'
              : 'Track progress toward the things you’re saving for. Log a contribution whenever you set money aside.'}
          </p>
        </div>
        {canMutate && (
          <button
            type="button"
            onClick={() => setAdding(true)}
            className="btn btn-primary shrink-0"
          >
            <Plus size={16} /> {isHousehold ? 'New shared goal' : 'New goal'}
          </button>
        )}
      </div>

      {(error || rowError) && (
        <div className="note note-error mt-4 flex items-start justify-between">
          <span>{error ?? rowError}</span>
          <button
            type="button"
            onClick={() => {
              clearError()
              setRowError(null)
            }}
            className="ml-3 text-loss hover:text-loss"
          >
            ×
          </button>
        </div>
      )}

      <div className="mt-6 grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
        {loading && rows.length === 0 && (
          <div className="card px-4 py-6 text-center text-soft">Loading…</div>
        )}
        {!loading && rows.length === 0 && (
          <div className="rounded-lg border border-dashed border-stroke bg-surface px-4 py-6 text-center text-sub">
            <PiggyBank size={24} className="mx-auto mb-1 text-soft" />
            {isHousehold
              ? canMutate
                ? 'No shared goals yet — create one to start tracking household savings.'
                : 'No shared goals yet. Ask an owner or contributor to create one.'
              : 'No goals yet — name something you’re saving for and log contributions as you go.'}
            {canMutate && (
              <div>
                <button
                  type="button"
                  onClick={() => setAdding(true)}
                  className="btn btn-primary mt-3"
                >
                  <Plus size={16} /> {isHousehold ? 'Create the first shared goal' : 'Create your first goal'}
                </button>
              </div>
            )}
          </div>
        )}
        {rows.map((g) => (
          <GoalCard
            key={g.id}
            goal={g}
            linkedAccount={g.account_id ? accountsById.get(g.account_id) : undefined}
            canMutate={canMutate}
            onEdit={() => setEditing(g)}
            onDelete={async () => {
              if (!window.confirm(`Delete goal "${g.name}"?`)) return
              try {
                await remove(g.id)
              } catch (e) {
                setRowError(errMsg(e))
              }
            }}
            onContribute={() => setContributing(g)}
            loadHistory={history}
          />
        ))}
      </div>

      {adding && (
        <GoalFormModal
          mode="create"
          isHousehold={isHousehold}
          accounts={accounts}
          onClose={() => setAdding(false)}
          onSubmit={async (input) => {
            await create(input)
            setAdding(false)
          }}
        />
      )}
      {editing && (
        <GoalFormModal
          mode="edit"
          isHousehold={isHousehold}
          goal={editing}
          accounts={accounts}
          onClose={() => setEditing(null)}
          onSubmit={async (input) => {
            await update(editing.id, input)
            setEditing(null)
          }}
        />
      )}
      {contributing && (
        <ContributionModal
          goal={contributing}
          onClose={() => setContributing(null)}
          onSubmit={async (amount) => {
            await contribute(contributing.id, amount)
            setContributing(null)
          }}
        />
      )}
    </div>
  )
}

type CardProps = {
  goal: SavingsGoal
  linkedAccount?: Account
  canMutate: boolean
  onEdit: () => void
  onDelete: () => Promise<void>
  onContribute: () => void
  loadHistory: (id: number) => Promise<GoalContribution[]>
}

function GoalCard({ goal, linkedAccount, canMutate, onEdit, onDelete, onContribute, loadHistory }: CardProps) {
  const [showHistory, setShowHistory] = useState(false)
  const load = useCallback(() => loadHistory(goal.id), [loadHistory, goal.id])
  const historyId = `goal-history-${goal.id}`
  const pct = Math.round(goal.progress_pct * 100)
  const colorClass = pct >= 100 ? 'bg-income' : pct >= 80 ? 'bg-chart' : 'bg-soft'
  return (
    <div className="card card-pad">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <h2 className="truncate text-base font-semibold text-ink">{goal.name}</h2>
          {linkedAccount && (
            <p className="mt-0.5 text-xs text-sub">linked to {linkedAccount.name}</p>
          )}
        </div>
        {canMutate && (
          <div className="flex shrink-0 items-center gap-1 text-soft">
            <button type="button" onClick={onEdit} aria-label={`Edit ${goal.name} goal`} className="icon-btn"><Pencil size={16} /></button>
            <button type="button" onClick={onDelete} aria-label={`Delete ${goal.name} goal`} className="icon-btn hover:text-loss"><Trash2 size={16} /></button>
          </div>
        )}
      </div>
      <div className="mt-3 flex items-baseline justify-between text-sm">
        <AmountDisplay amount={goal.current_amount} currency="USD" />
        <span className="text-xs text-sub">of <AmountDisplay amount={goal.target_amount} currency="USD" /></span>
      </div>
      <div className="mt-2 h-2 w-full overflow-hidden rounded-full bg-muted">
        <div className={['h-full', colorClass].join(' ')} style={{ width: `${Math.min(100, pct)}%` }} />
      </div>
      <div className="mt-1 flex justify-between text-xs text-sub">
        <span>{pct}%</span>
        <span><AmountDisplay amount={goal.remaining} currency="USD" /> remaining</span>
      </div>
      {goal.target_date && (
        <p className="mt-2 text-xs text-sub">Target: {goal.target_date}</p>
      )}
      {canMutate && (
        <button
          type="button"
          onClick={onContribute}
          className="btn btn-tint mt-3 flex w-full"
        >
          <Coins size={14} /> Log contribution
        </button>
      )}
      <button
        type="button"
        onClick={() => setShowHistory((v) => !v)}
        aria-expanded={showHistory}
        aria-controls={historyId}
        className="mt-2 flex min-h-9 w-full items-center justify-center gap-1 rounded-md px-3 py-1.5 text-sm text-sub hover:bg-muted hover:text-ink"
      >
        <History size={14} /> {showHistory ? 'Hide history' : 'History'}
        <ChevronDown size={14} className={showHistory ? 'rotate-180 transition-transform' : 'transition-transform'} />
      </button>
      {showHistory && (
        <div id={historyId}>
          {/* Re-mounts after a contribution changes the total, so the list reloads. */}
          <GoalHistory key={goal.current_amount} goalName={goal.name} currentAmount={goal.current_amount} load={load} />
        </div>
      )}
    </div>
  )
}

type FormProps = {
  mode: 'create' | 'edit'
  isHousehold: boolean
  goal?: SavingsGoal
  accounts: Account[]
  onClose: () => void
  onSubmit: (input: GoalInput) => Promise<void>
}

function GoalFormModal({ mode, isHousehold, goal, accounts, onClose, onSubmit }: FormProps) {
  const [name, setName] = useState(goal?.name ?? '')
  const [target, setTarget] = useState<string>(goal?.target_amount ?? '0')
  const [targetDate, setTargetDate] = useState<string>(goal?.target_date ?? '')
  const [accountID, setAccountID] = useState<string>(goal?.account_id ? String(goal.account_id) : '')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async () => {
    setError(null)
    if (!name.trim()) {
      setError('Name is required.')
      return
    }
    if (!target.trim()) {
      setError('Target amount is required.')
      return
    }
    setSubmitting(true)
    try {
      await onSubmit({
        name: name.trim(),
        target_amount: target,
        target_date: targetDate === '' ? null : targetDate,
        account_id: accountID === '' ? null : Number(accountID),
      })
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  const noun = isHousehold ? 'shared goal' : 'goal'

  return (
    <Modal title={mode === 'create' ? `New ${noun}` : `Edit "${goal?.name}"`} onClose={onClose}>
      <div className="sheet-body space-y-4">
        {error && <div className="note note-error">{error}</div>}
        <Field label="Name">
          <input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field label="Target amount">
          <input className={inputClass} value={target} onChange={(e) => setTarget(e.target.value)} inputMode="decimal" />
        </Field>
        <Field label="Target date (optional)">
          <input type="date" className={inputClass} value={targetDate} onChange={(e) => setTargetDate(e.target.value)} />
        </Field>
        {!isHousehold && (
          <Field label="Linked account (optional)">
            <select className={inputClass} value={accountID} onChange={(e) => setAccountID(e.target.value)}>
              <option value="">(none)</option>
              {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
            </select>
          </Field>
        )}
      </div>
      <ModalFooter
        submitting={submitting}
        submitLabel={mode === 'create' ? 'Create' : 'Save'}
        onCancel={onClose}
        onSubmit={submit}
      />
    </Modal>
  )
}

type ContribProps = {
  goal: SavingsGoal
  onClose: () => void
  onSubmit: (amount: string) => Promise<void>
}

function ContributionModal({ goal, onClose, onSubmit }: ContribProps) {
  const [amount, setAmount] = useState('0.00')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async () => {
    setError(null)
    if (!amount.trim() || amount === '0' || amount === '0.00') {
      setError('Enter a non-zero amount. Use a negative number to record a withdrawal.')
      return
    }
    setSubmitting(true)
    try {
      await onSubmit(amount)
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Modal title={`Contribute to "${goal.name}"`} onClose={onClose}>
      <div className="sheet-body space-y-4">
        {error && <div className="note note-error">{error}</div>}
        <Field label="Amount (negative = withdrawal)">
          <input className={inputClass} value={amount} onChange={(e) => setAmount(e.target.value)} inputMode="decimal" />
        </Field>
        <p className="text-xs text-sub">Current balance: <AmountDisplay amount={goal.current_amount} currency="USD" /> of <AmountDisplay amount={goal.target_amount} currency="USD" /></p>
      </div>
      <ModalFooter submitting={submitting} submitLabel="Log" onCancel={onClose} onSubmit={submit} />
    </Modal>
  )
}

function Modal({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  return (
    <ModalShell title={title} onClose={onClose}>{children}</ModalShell>
  )
}

function ModalFooter({ submitting, submitLabel, onCancel, onSubmit }: { submitting: boolean; submitLabel: string; onCancel: () => void; onSubmit: () => Promise<void> }) {
  return (
    <div className="sheet-foot">
      <button type="button" onClick={onCancel} className="btn">Cancel</button>
      <button
        type="button"
        onClick={onSubmit}
        disabled={submitting}
        className="btn btn-primary"
      >
        {submitting ? 'Saving…' : submitLabel}
      </button>
    </div>
  )
}
