import { useState, type FormEvent } from 'react'
import { errMsg } from '../../lib/errors'
import type { SavingsGoal } from '../../types/savingsGoal'
import { AmountDisplay } from '../AmountDisplay'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'
import { ModalShell } from '../ModalShell'

export function ContributionModal({ goal, onClose, onSubmit }: {
  goal: SavingsGoal
  onClose: () => void
  onSubmit: (amount: string) => Promise<void>
}) {
  const [amount, setAmount] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError(null)
    if (!/[1-9]/.test(amount)) {
      setError('Enter an amount. Start it with a minus sign to take money out.')
      return
    }
    setSubmitting(true)
    try {
      await onSubmit(amount.trim())
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <ModalShell
      title="Contribute"
      sub={<>{goal.name} · <AmountDisplay amount={goal.current_amount} currency="USD" /> of <AmountDisplay amount={goal.target_amount} currency="USD" /></>}
      aria-label={`Contribute to ${goal.name}`}
      onClose={onClose}
      closeDisabled={submitting}
    >
      <form className="contents" onSubmit={(e) => void submit(e)}>
        <div className="sheet-body space-y-4">
          <Field label="Amount (negative to withdraw)" error={error}>
            <input autoFocus className={inputClass} value={amount} onChange={(e) => setAmount(e.target.value)} inputMode="text" placeholder="250.00" />
          </Field>
        </div>
        <div className="sheet-foot">
          <button type="button" onClick={onClose} disabled={submitting} className="btn">Cancel</button>
          <button type="submit" disabled={submitting} className="btn btn-primary">{submitting ? 'Saving…' : 'Save contribution'}</button>
        </div>
      </form>
    </ModalShell>
  )
}
