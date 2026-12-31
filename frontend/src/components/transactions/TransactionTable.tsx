import { useEffect, useRef, type ReactNode } from 'react'
import { ROW } from './rowLayout'

// One grid for the head and every row, so the columns line up. Browsing has
// no selection column; selection mode adds it to the head and every row, so
// nothing moves when selection starts or ends. A narrow list keeps the
// merchant, the amount and the category under them (#1098); wider ones add a
// column each.
const COLUMNS = 'grid grid-cols-[minmax(0,1fr)_auto_auto] @2xl:grid-cols-[minmax(0,1.9fr)_minmax(0,1.2fr)_auto_auto]'
const WITH_ACCOUNT = '@4xl:grid-cols-[minmax(0,1.9fr)_minmax(0,1.15fr)_minmax(0,1fr)_auto_auto]'
const SELECTING_COLUMNS = 'grid grid-cols-[auto_minmax(0,1fr)_auto_auto] @2xl:grid-cols-[auto_minmax(0,1.9fr)_minmax(0,1.2fr)_auto_auto]'
const SELECTING_WITH_ACCOUNT = '@4xl:grid-cols-[auto_minmax(0,1.9fr)_minmax(0,1.15fr)_minmax(0,1fr)_auto_auto]'

// TransactionTable is the frame around the rows.
export function TransactionTable({ showAccount, selecting, allSelected, selectedCount, selectableCount, onSelectAll, readOnly = false, children }: {
  showAccount: boolean
  selecting: boolean
  allSelected: boolean
  selectedCount: number
  selectableCount: number
  // Absent when no row on this page can be selected.
  onSelectAll?: () => void
  // Read-only rows open nothing, so they have no Details column.
  readOnly?: boolean
  children: ReactNode
}) {
  const allBox = useRef<HTMLInputElement>(null)
  const mixed = selecting && selectedCount > 0 && !allSelected
  useEffect(() => {
    if (allBox.current) allBox.current.indeterminate = mixed
  }, [mixed])
  const grid = selecting ? SELECTING_COLUMNS : COLUMNS
  const accountGrid = showAccount ? (selecting ? SELECTING_WITH_ACCOUNT : WITH_ACCOUNT) : ''
  return (
    <div className="@container">
      <div role="table" aria-label="Transactions" className={`${grid} ${accountGrid}`}>
        <div role="row" className={`table-head min-h-10 ${ROW}`}>
          {selecting && (
            <span role="columnheader" className="flex">
              <input
                ref={allBox}
                type="checkbox"
                aria-label={`Select all ${selectableCount} selectable transactions on this page`}
                aria-checked={mixed ? 'mixed' : allSelected}
                checked={allSelected}
                disabled={!onSelectAll}
                onChange={onSelectAll}
              />
            </span>
          )}
          <span role="columnheader">Merchant · Date</span>
          <span role="columnheader" className="hidden @2xl:block">Category</span>
          {showAccount && <span role="columnheader" className="hidden @4xl:block">Account</span>}
          <span role="columnheader" className="text-right">Amount</span>
          {!readOnly && <span role="columnheader" className="w-8.5 @max-2xl:-ml-2 @max-2xl:-mr-1.5 @max-2xl:w-6"><span className="sr-only">Details</span></span>}
        </div>
        {children}
      </div>
    </div>
  )
}
