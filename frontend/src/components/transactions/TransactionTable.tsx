import type { ReactNode } from 'react'

// TransactionTable is the frame around the rows. A phone keeps two columns; the
// rows show the rest under the name.
export function TransactionTable({ showAccount, allSelected, onSelectAll, children }: {
  showAccount: boolean
  allSelected: boolean
  // Absent when no row on this page can be selected.
  onSelectAll?: () => void
  children: ReactNode
}) {
  return (
    // table-scroll keeps absolutely positioned screen-reader labels inside.
    <div className="card table-scroll mt-4">
      <table className="min-w-full divide-y divide-line text-sm">
        <thead className="table-head">
          <tr>
            <th className="w-9 px-2 py-2 md:w-10 md:px-3">
              <input
                type="checkbox"
                aria-label="Select all transactions on this page"
                checked={allSelected}
                disabled={!onSelectAll}
                onChange={onSelectAll}
                className="h-4 w-4"
              />
            </th>
            <th className="hidden px-3 py-2 text-left md:table-cell">Date</th>
            <th className="px-2 py-2 text-left md:px-3">
              <span className="flex justify-between gap-2">
                Name
                <span className="md:hidden">Amount</span>
              </span>
            </th>
            <th className="hidden px-3 py-2 text-left md:table-cell">Bank description</th>
            <th className="hidden px-3 py-2 text-right md:table-cell">Amount</th>
            {showAccount && <th className="hidden px-3 py-2 text-left md:table-cell">Account</th>}
            <th className="hidden px-3 py-2 text-left md:table-cell">Category</th>
            <th className="hidden px-3 py-2 md:table-cell"><span className="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody className="divide-y divide-line">{children}</tbody>
      </table>
    </div>
  )
}
