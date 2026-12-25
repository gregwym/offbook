import { useState, type ReactNode } from 'react'
import { categoryPath, number } from '../../lib/organize'
import type { OrganizeOption, OrganizeTransaction } from '../../types/organize'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'

// Entries lists transactions with the columns of the Transactions page, the
// first ten until asked for all. `box` puts a control in front of each.
export function Entries({ list, options, accountName, wide, box }: {
  list: OrganizeTransaction[]
  options: OrganizeOption[]
  accountName: (id: number) => string | undefined
  wide: boolean
  box?: (t: OrganizeTransaction) => ReactNode
}) {
  const [all, setAll] = useState(false)
  const shown = all ? list : list.slice(0, 10)
  const account = (t: OrganizeTransaction) => accountName(t.account_id) ?? `#${t.account_id}`
  return <>
    {wide ? <table className="w-full table-fixed text-left text-xs [overflow-wrap:normal]">
      <colgroup>{[...(box ? ['w-8'] : []), 'w-20', 'w-40', '', 'w-28', 'w-32', 'w-44'].map((w, i) => <col key={i} className={w} />)}</colgroup>
      <thead className="table-head">
        <tr className="*:whitespace-nowrap *:px-2 *:py-1">
          {box && <th />}<th>Date</th><th>Name</th><th>Bank description</th><th className="text-right">Amount</th><th>Account</th><th>Category</th>
        </tr>
      </thead>
      <tbody>
        {shown.map(t => <tr key={t.id} className="border-t border-line *:truncate *:px-2 *:py-1.5">
          {box && <td>{box(t)}</td>}
          <td className="text-body"><DateDisplay value={t.date} /></td>
          <td className="font-medium text-ink" title={t.name}>{t.name}</td>
          <td className="text-sub" title={t.bank_description}>{t.bank_description || '—'}</td>
          <td className="text-right"><AmountDisplay amount={t.amount} currency={t.currency} inflow /></td>
          <td className="text-body">{account(t)}</td>
          <td><span className="inline-block max-w-full truncate rounded border border-stroke px-1.5 py-0.5 text-body">{categoryPath(options, t.category_id)}</span></td>
        </tr>)}
      </tbody>
    </table> : shown.map(t => {
      const details = [t.bank_description, account(t), categoryPath(options, t.category_id)].filter(Boolean).join(' · ')
      return <div key={t.id} className="card mb-1.5 px-2.5 py-1.5">
        <div className="flex min-w-0 items-center gap-2 text-xs">
          {box?.(t)}
          <span className="shrink-0 whitespace-nowrap text-sub"><DateDisplay value={t.date} /></span>
          <span className="min-w-0 flex-1 truncate font-medium text-ink">{t.name}</span>
          <span className="shrink-0 whitespace-nowrap text-right"><AmountDisplay amount={t.amount} currency={t.currency} inflow /></span>
        </div>
        <div className={'mt-0.5 truncate text-[11px] text-sub' + (box ? ' pl-6' : '')} title={details}>{details}</div>
      </div>
    })}
    {list.length > 10 && !all && <button type="button" onClick={() => setAll(true)}
      className="link text-xs">Show all {number(list.length)}</button>}
  </>
}
