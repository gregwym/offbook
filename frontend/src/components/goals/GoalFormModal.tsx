import { useState } from 'react'
import type { GoalInput } from '../../hooks/useScopedGoals'
import { subDecimal } from '../../lib/decimal'
import { errMsg } from '../../lib/errors'
import type { Account } from '../../types/account'
import type { SavingsGoal } from '../../types/savingsGoal'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'
import { ModalShell } from '../ModalShell'

export function GoalFormModal({ isHousehold, goal, accounts, linkedToHidden, onClose, onSubmit }: {
  isHousehold: boolean
  // Set when an existing goal is being changed.
  goal?: SavingsGoal
  accounts: Account[]
  // The goal's account is hidden. It keeps the link until another is chosen.
  linkedToHidden: boolean
  onClose: () => void
  onSubmit: (input: GoalInput) => Promise<void>
}) {
  const [name, setName] = useState(goal?.name ?? '')
  const [target, setTarget] = useState(goal ? subDecimal(goal.target_amount, '0') : '')
  // The API sends the date with a time.
  const [targetDate, setTargetDate] = useState(goal?.target_date?.slice(0, 10) ?? '')
  const [accountID, setAccountID] = useState(goal?.account_id ? String(goal.account_id) : '')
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
    <ModalShell title={goal ? `Edit ${noun}` : `New ${noun}`} onClose={onClose} closeDisabled={submitting}>
      <div className="sheet-body space-y-4">
        {error && <div role="alert" className="note note-error">{error}</div>}
        <Field label="Name">
          <input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} placeholder="e.g. Emergency fund" />
        </Field>
        <Field label="Target amount">
          <input className={inputClass} value={target} onChange={(e) => setTarget(e.target.value)} inputMode="decimal" placeholder="5000.00" />
        </Field>
        <Field label="Target date (optional)">
          <input type="date" className={inputClass} value={targetDate} onChange={(e) => setTargetDate(e.target.value)} />
        </Field>
        {!isHousehold && (
          <Field label="Linked account (optional)">
            <select className={inputClass} value={accountID} onChange={(e) => setAccountID(e.target.value)}>
              <option value="">None</option>
              {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
              {linkedToHidden && <option value={goal?.account_id ?? ''}>Hidden account</option>}
            </select>
          </Field>
        )}
      </div>
      <div className="sheet-foot">
        <button type="button" onClick={onClose} disabled={submitting} className="btn">Cancel</button>
        <button type="button" onClick={() => void submit()} disabled={submitting} className="btn btn-primary">
          {submitting ? 'Saving…' : goal ? 'Save' : 'Create'}
        </button>
      </div>
    </ModalShell>
  )
}
