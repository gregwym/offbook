import type { ReactNode } from 'react'

// DetailTable is a table in a detail drawer: a name on the left, amounts on the right.
export function DetailTable({ caption, head, children }: { caption: string; head: ReactNode[]; children: ReactNode }) {
  return (
    <div className="table-scroll mt-6">
      <table className="w-full whitespace-nowrap text-[0.8125rem] [&_td]:pl-4 [&_th:not(:first-child)]:pl-4">
        <caption className="pb-2 text-left text-sm font-semibold text-ink">{caption}</caption>
        <thead>
          <tr className="text-xs text-sub">
            {head.map((h, i) => <th key={i} scope="col" className={`pb-2 font-medium ${i === 0 ? 'text-left' : 'text-right'}`}>{h}</th>)}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}
