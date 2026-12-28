import type { ReactNode } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import type { TransactionActions } from '../../hooks/useTransactionActions'
import { uncounted } from '../../lib/transactionRows'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { CategoryPicker } from '../CategoryPicker'

// BulkActionsBar edits the selected rows together.
export function BulkActionsBar({ rows, selectableCount, actions, categories, categoryByID, onNewCategory }: {
  rows: Transaction[]
  // How many rows on the current page can be edited in bulk.
  selectableCount: number
  actions: TransactionActions
  categories: Category[]
  categoryByID: Map<number, Category>
  // Offered when the user may add categories.
  onNewCategory?: (name: string, apply: (category: Category) => void) => void
}) {
  const { busy, edit } = actions
  const ids = rows.map((t) => t.id)
  // A transfer is out of spending already, so hiding it would change nothing.
  const hideable = rows
    .filter((t) => t.hidden_at == null && !uncounted(t, categoryByID.get(t.category_id ?? 0)))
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
      className="sticky top-0 z-10 flex flex-wrap items-center gap-2 border-t border-line bg-tint px-3.5 py-2.5 md:px-5"
    >
      <span className="mr-1 font-semibold text-accent">
        <span>{rows.length} selected</span>
        <span className="font-normal text-sub"> of {selectableCount} selectable on this page</span>
      </span>
      {rows.length > 0 && (
        <>
          <div className="w-44 max-w-full">
            <CategoryPicker
              compact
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
          <button type="button" onClick={() => actions.select([])} className="link ml-auto min-h-9 px-2 text-sm">
            Clear
          </button>
        </>
      )}
    </div>
  )
}

function SecondaryButton({ disabled, onClick, children }: { disabled: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onClick}
      className="btn btn-sm"
    >
      {children}
    </button>
  )
}
