import { useState } from 'react'
import type { BudgetInput, BudgetRow } from '../../hooks/useScopedBudgets'
import { useAuthStore } from '../../store/authStore'
import type { Category } from '../../types/category'
import { BUDGET_PERIODS, type BudgetPeriod } from '../../types/budget'
import { CategoryPicker } from '../CategoryPicker'
import { ModalShell } from '../ModalShell'
import { NewCategoryDialog } from '../NewCategoryDialog'
import { describeError } from '../../lib/errors'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'

type FormProps = {
  mode: 'create' | 'edit'
  isHousehold: boolean
  categories: Category[]
  budget?: BudgetRow
  onClose: () => void
  onSubmit: (input: BudgetInput) => Promise<void>
}

export function BudgetFormModal({ mode, isHousehold, categories, budget, onClose, onSubmit }: FormProps) {
  const [categoryID, setCategoryID] = useState<number | ''>(budget?.category_id ?? '')
  const [period, setPeriod] = useState<BudgetPeriod>(budget?.period ?? 'monthly')
  const [amount, setAmount] = useState<string>(budget?.amount ?? '0')
  const [rollover, setRollover] = useState<boolean>(budget?.rollover ?? false)
  const [rolloverStart, setRolloverStart] = useState<string>(trimZeros(budget?.rollover_start ?? '0'))
  const [startError, setStartError] = useState<string | null>(null)
  const [isActive, setIsActive] = useState<boolean>(budget?.is_active ?? true)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [categoryError, setCategoryError] = useState<string | null>(null)
  const [creatingCategory, setCreatingCategory] = useState<string | null>(null)
  const canManageCategories = useAuthStore((s) => s.user?.is_admin === true)
  const pickerCategories = categories
  const [amountError, setAmountError] = useState<string | null>(null)

  const submit = async () => {
    setError(null)
    setCategoryError(null)
    setAmountError(null)
    setStartError(null)
    if (categoryID === '' || !Number.isInteger(categoryID) || categoryID <= 0) {
      setCategoryError('Pick a category.')
      return
    }
    if (!amount.trim()) {
      setAmountError('Amount is required.')
      return
    }
    const start = rolloverStart.trim() === '' ? '0' : rolloverStart.trim()
    if (rollover && !/^\d+(\.\d+)?$/.test(start)) {
      setStartError('Enter a starting balance of 0 or more, like 40.00.')
      return
    }
    setSubmitting(true)
    try {
      await onSubmit({
        category_id: Number(categoryID),
        period,
        amount,
        rollover,
        // Kept while rollover is off so re-enabling restores it; the backend
        // ignores it until rollover is on.
        rollover_start: rollover ? start : (budget?.rollover_start ?? '0'),
        is_active: isActive,
      })
    } catch (err) {
      const { code, message } = describeError(err)
      if (code === 'DUPLICATE_ACTIVE_BUDGET' || code === 'UNKNOWN_CATEGORY') {
        setCategoryError(message)
      } else if (code === 'INVALID_BUDGET_AMOUNT') {
        setAmountError(message)
      } else if (code === 'INVALID_ROLLOVER_START') {
        setStartError(message)
      } else {
        setError(message)
      }
    } finally {
      setSubmitting(false)
    }
  }

  const noun = isHousehold ? 'shared budget' : 'budget'

  return (
    <ModalShell aria-label={mode === 'create' ? `New ${noun}` : `Edit ${noun}`}>
      <div className="border-b border-gray-200 px-5 py-3 text-lg font-semibold text-gray-900">
        {mode === 'create' ? `New ${noun}` : `Edit ${noun}`}
      </div>
      <div className="space-y-3 px-5 py-4">
        {error && <div className="rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">{error}</div>}
        <Field label="Category" plain error={categoryError}>
          <CategoryPicker
            label="Category"
            value={categoryID === '' ? '' : String(categoryID)}
            placeholder="— pick one —"
            categories={pickerCategories}
            extras={[{ value: '', label: '— pick one —' }]}
            onChange={(value) => setCategoryID(value === '' ? '' : Number(value))}
            // Shared budgets can use the whole instance-wide catalog,
            // including custom shared categories. Only administrators add new
            // categories from any picker.
            onNew={canManageCategories ? (name) => setCreatingCategory(name) : undefined}
          />
        </Field>
        {canManageCategories && creatingCategory !== null && (
          <NewCategoryDialog
            initialName={creatingCategory}
            onCreated={(c) => { setCreatingCategory(null); setCategoryID(c.id); setCategoryError(null) }}
            onCancel={() => setCreatingCategory(null)}
          />
        )}
        <div className="grid grid-cols-2 gap-3">
          <Field label="Period">
            <select className={inputClass} value={period} onChange={(e) => setPeriod(e.target.value as BudgetPeriod)}>
              {BUDGET_PERIODS.map((p) => <option key={p} value={p}>{p}</option>)}
            </select>
          </Field>
          <Field label="Amount (USD)" error={amountError}>
            <input className={inputClass} value={amount} onChange={(e) => setAmount(e.target.value)} inputMode="decimal" />
          </Field>
        </div>
        <label className="flex items-start gap-2 text-sm text-gray-700">
          <input type="checkbox" className="mt-1" checked={rollover} onChange={(e) => setRollover(e.target.checked)} />
          <span>
            Roll unspent balance into the next {period === 'monthly' ? 'month' : period === 'weekly' ? 'week' : 'year'}
            <span className="block text-xs text-gray-500">
              You can set a starting balance. An overspent period resets the balance to zero.
            </span>
          </span>
        </label>
        {rollover && (
          <div>
            <Field label="Starting balance (USD)" error={startError}>
              <input
                className={inputClass}
                value={rolloverStart}
                onChange={(e) => setRolloverStart(e.target.value)}
                inputMode="decimal"
                placeholder="0.00"
                aria-describedby="rollover-start-help"
              />
            </Field>
            <p id="rollover-start-help" className="mt-1 text-xs text-gray-500">
              Already have money set aside for this category? Enter it to carry it in now.
            </p>
          </div>
        )}
        <label className="flex items-center gap-2 text-sm text-gray-700">
          <input type="checkbox" checked={isActive} onChange={(e) => setIsActive(e.target.checked)} />
          Active
        </label>
      </div>
      <div className="flex justify-end gap-2 border-t border-gray-200 px-5 py-3">
        <button type="button" onClick={onClose} className="rounded-md border border-gray-300 px-3 py-1.5 text-sm">Cancel</button>
        <button
          type="button"
          onClick={submit}
          disabled={submitting}
          className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
        >
          {submitting ? 'Saving…' : mode === 'create' ? 'Create' : 'Save'}
        </button>
      </div>
    </ModalShell>
  )
}

// trimZeros renders a NUMERIC(30,18) string ("40.000000000000000000") as a
// short editable value ("40"), without float conversion.
function trimZeros(v: string): string {
  return v.includes('.') ? v.replace(/0+$/, '').replace(/\.$/, '') : v
}
