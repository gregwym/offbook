import type { ReactNode } from 'react'
import { CheckCheck, Eye, EyeOff, Undo2 } from 'lucide-react'
import type { TransactionActions } from '../../hooks/useTransactionActions'
import { excludedAsTransfer } from '../../lib/transactionRows'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { CategoryPicker } from '../CategoryPicker'

// BulkActionsBar edits the selected rows together.
export function BulkActionsBar({ rows, actions, needsReview, categories, categoryByID, onNewCategory }: {
  rows: Transaction[]
  actions: TransactionActions
  needsReview: boolean
  categories: Category[]
  categoryByID: Map<number, Category>
  // Offered when the user may add categories.
  onNewCategory?: (name: string, apply: (category: Category) => void) => void
}) {
  const { busy, review, edit } = actions
  const ids = rows.map((t) => t.id)
  // A transfer is out of spending already, so hiding it would change nothing.
  const hideable = rows
    .filter((t) => t.hidden_at == null && !excludedAsTransfer(t, categoryByID.get(t.category_id ?? 0)))
    .map((t) => t.id)
  const move = (category: Category) => edit(ids, { category_id: category.id }, (count) => `${count} moved to ${category.name}.`)
  const setCategory = (value: string) => {
    const category = categoryByID.get(Number(value))
    if (category) void move(category)
    // System rows can return to Reconciliation, so say what was cleared, not
    // where the rows ended up.
    else if (value === 'null') void edit(ids, { clear_category: true }, (count) => `Cleared category on ${count}.`)
  }
  return (
    <div
      role="region"
      aria-label="Bulk actions"
      className="sticky top-(--app-header-height) z-10 mt-4 flex flex-wrap items-center gap-2 rounded-md border border-indigo-200 bg-indigo-50 px-3 py-2 text-sm text-indigo-900"
    >
      <span className="font-medium">{rows.length} selected</span>
      <button
        type="button"
        disabled={busy}
        onClick={() => void review(ids, true)}
        className="inline-flex min-h-9 items-center gap-1.5 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
      >
        <CheckCheck size={16} /> Mark reviewed
      </button>
      {!needsReview && (
        <SecondaryButton disabled={busy} onClick={() => void review(ids, false)}><Undo2 size={16} /> Needs review</SecondaryButton>
      )}
      <div className="w-44 max-w-full">
        <CategoryPicker
          label="Set category for selected"
          value=""
          placeholder="Set category…"
          categories={categories}
          extras={[{ value: 'null', label: 'Uncategorized' }]}
          disabled={busy}
          onChange={setCategory}
          onNew={onNewCategory && ((name) => onNewCategory(name, (category) => void move(category)))}
        />
      </div>
      {hideable.length > 0 && (
        <SecondaryButton disabled={busy} onClick={() => void edit(hideable, { hidden: true }, (count) => `${count} hidden from spending and budgets.`)}>
          <EyeOff size={16} /> Hide
        </SecondaryButton>
      )}
      {rows.some((t) => t.hidden_at != null) && (
        <SecondaryButton disabled={busy} onClick={() => void edit(ids, { hidden: false }, (count) => `${count} back in spending and budgets.`)}>
          <Eye size={16} /> Unhide
        </SecondaryButton>
      )}
      <button type="button" onClick={() => actions.select([])} className="ml-auto min-h-9 px-2 text-sm text-indigo-700 underline">
        Clear
      </button>
    </div>
  )
}

function SecondaryButton({ disabled, onClick, children }: { disabled: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onClick}
      className="inline-flex min-h-9 items-center gap-1.5 rounded-md border border-indigo-300 bg-surface px-3 py-1.5 text-sm font-medium text-indigo-800 hover:bg-indigo-100 disabled:opacity-50"
    >
      {children}
    </button>
  )
}
