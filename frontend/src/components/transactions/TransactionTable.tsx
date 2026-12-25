import type { ReactNode } from 'react'

// One grid for the head and every row, so the columns line up. A narrow list
// keeps the merchant, the amount and the category under them (#1098); wider
// ones add the icon and a column each. Rows are the same elements at every
// width.
const COLUMNS = 'grid grid-cols-[auto_minmax(0,1fr)_auto_auto] @2xl:grid-cols-[auto_minmax(0,1.9fr)_minmax(0,1.2fr)_auto_auto]'
const WITH_ACCOUNT = '@4xl:grid-cols-[auto_minmax(0,1.9fr)_minmax(0,1.15fr)_minmax(0,1fr)_auto_auto]'
// The category's cell: under the name in a narrow list, a column in a wider one.
export const UNDER_NAME = '@max-2xl:col-start-2 @max-2xl:col-end-5 @max-2xl:row-start-2'
export const ROW = 'col-span-full grid grid-cols-subgrid items-center gap-x-3 px-3.5 md:px-5 @4xl:gap-x-5'

// TransactionTable is the frame around the rows.
export function TransactionTable({ showAccount, allSelected, onSelectAll, children }: {
  showAccount: boolean
  allSelected: boolean
  // Absent when no row on this page can be selected.
  onSelectAll?: () => void
  children: ReactNode
}) {
  return (
    <div className="@container">
      <div role="table" aria-label="Transactions" className={`${COLUMNS} ${showAccount ? WITH_ACCOUNT : ''}`}>
        <div role="row" className={`table-head min-h-10 ${ROW}`}>
          <span role="columnheader" className="flex">
            <input
              type="checkbox"
              aria-label="Select all transactions on this page"
              checked={allSelected}
              disabled={!onSelectAll}
              onChange={onSelectAll}
            />
          </span>
          <span role="columnheader">Merchant · Date</span>
          <span role="columnheader" className="hidden @2xl:block">Category</span>
          {showAccount && <span role="columnheader" className="hidden @4xl:block">Account</span>}
          <span role="columnheader" className="text-right">Amount</span>
          <span role="columnheader" className="w-8.5 @max-2xl:-ml-2 @max-2xl:-mr-1.5 @max-2xl:w-6"><span className="sr-only">Details</span></span>
        </div>
        {children}
      </div>
    </div>
  )
}
