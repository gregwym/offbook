import { useState, type ReactNode } from 'react'
import { categoryPath, number } from '../../lib/organize'
import type { OrganizeOption, OrganizeTransaction } from '../../types/organize'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'

// Entries lists transactions with the columns of the Transactions page, the
// first ten until asked for all. Every text is whole: this is what the owner
// decides by. `box` puts a control in front of each.
export function Entries({ list, options, accountName, onRecords, wide, box }: {
  list: OrganizeTransaction[]
  options: OrganizeOption[]
  accountName: (id: number) => string | undefined
  // Opens what the bank or the file said about one.
  onRecords: (t: OrganizeTransaction) => void
  wide: boolean
  box?: (t: OrganizeTransaction) => ReactNode
}) {
  const [all, setAll] = useState(false)
  const shown = all ? list : list.slice(0, 10)
  const account = (t: OrganizeTransaction) => accountName(t.account_id) ?? `#${t.account_id}`
  const records = (t: OrganizeTransaction) => <button type="button" onClick={() => onRecords(t)}
    aria-label={`Original records for ${t.name} ${t.id}`} className="link text-left text-xs pointer-coarse:min-h-10">Original records</button>
  return <>
    {wide ? <table className="w-full table-fixed text-left text-xs">
      <colgroup>{[...(box ? ['w-8'] : []), 'w-20', 'w-44', '', 'w-28', 'w-36', 'w-36', 'w-28'].map((w, i) => <col key={i} className={w} />)}</colgroup>
      <thead className="table-head">
        <tr className="*:whitespace-nowrap *:px-2 *:py-1">
          {box && <th />}<th>Date</th><th>Name</th><th>Bank description</th><th className="text-right">Amount</th><th>Account</th><th>Category</th><th />
        </tr>
      </thead>
      <tbody>
        {shown.map(t => <tr key={t.id} className="border-t border-line align-top wrap-anywhere *:px-2 *:py-1.5">
          {box && <td>{box(t)}</td>}
          <td className="whitespace-nowrap text-body"><DateDisplay value={t.date} /></td>
          <td className="font-medium text-ink">{t.name}</td>
          <td className="text-body">{bankText(t, t.name)}</td>
          <td className="whitespace-nowrap text-right"><AmountDisplay amount={t.amount} currency={t.currency} inflow /></td>
          <td className="text-body">{account(t)}</td>
          <td className="text-body">{categoryPath(options, t.category_id)}</td>
          <td className="whitespace-nowrap">{records(t)}</td>
        </tr>)}
      </tbody>
    </table> : shown.map(t => <div key={t.id} className="card mb-1.5 flex items-start gap-2 px-2.5 py-1.5 text-xs wrap-anywhere">
      {box?.(t)}
      <div className="min-w-0 flex-1 space-y-0.5">
        <div className="flex flex-wrap items-baseline justify-between gap-x-2 text-sub">
          <span className="whitespace-nowrap"><DateDisplay value={t.date} /></span>
          <span className="whitespace-nowrap"><AmountDisplay amount={t.amount} currency={t.currency} inflow /></span>
        </div>
        <p className="font-medium text-ink">{t.name}</p>
        <BankLine t={t} name={t.name} />
        <p className="text-sub">{account(t)} · {categoryPath(options, t.category_id)}</p>
        {records(t)}
      </div>
    </div>)}
    {list.length > 10 && !all && <button type="button" onClick={() => setAll(true)}
      className="link text-xs">Show all {number(list.length)}</button>}
  </>
}

// bankText is the bank's own text next to a name, not written out twice.
function bankText({ bank_description: raw }: OrganizeTransaction, name: string) {
  if (!raw) return 'None'
  return raw.toLowerCase() === name.toLowerCase() ? 'Same as the name' : raw
}

export function BankLine({ t, name }: { t: OrganizeTransaction, name: string }) {
  return <p className="text-xs text-body wrap-anywhere"><span className="text-sub">Bank description:</span> {bankText(t, name)}</p>
}
