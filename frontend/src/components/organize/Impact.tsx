import { categoryPath, groupBy, targetPath, totals, transactions, type OrganizeRow } from '../../lib/organize'
import type { OrganizeOption, OrganizeTransaction } from '../../types/organize'
import { AmountDisplay } from '../AmountDisplay'

export function Totals({ list }: { list: OrganizeTransaction[] }) {
  return <div className="flex flex-wrap gap-x-3 font-medium tabular-nums">
    <span>{transactions(list.length)}</span>
    {totals(list).map(total => <AmountDisplay key={total.currency} amount={total.amount} currency={total.currency} />)}
  </div>
}

// Impact sums up what applying changes, including which budget counts it.
export function Impact({ rows, options, inbox }: { rows: OrganizeRow[], options: OrganizeOption[], inbox: number }) {
  const budget = (id?: number | null) => options.find(o => o.id === id)?.budget || 'No active budget'
  const moves: { label: string, budgets: string, transaction: OrganizeTransaction }[] = []
  let kept = 0
  for (const { target, selected } of rows) {
    for (const t of selected) {
      if (!target || target.kind === 'keep' || target.kind === 'existing' && target.id === t.category_id) {
        kept++
        continue
      }
      const from = budget(t.category_id)
      const to = budget(target.kind === 'existing' ? target.id : target.parent)
      moves.push({
        label: categoryPath(options, t.category_id) + ' → ' + targetPath(target, options),
        budgets: from === to ? '' : `Budget · ${from} → ${to}`, transaction: t,
      })
    }
  }
  const created = [...new Set(rows.flatMap(r => r.target?.kind === 'create' ? [targetPath(r.target, options)] : []))]
  const left = inbox - rows.flatMap(r => r.selected).filter(t => t.unreviewed).length
  return <>
    {groupBy(moves, m => m.label).map(([label, list]) => <div key={label} className="space-y-1 border-b border-gray-200 pb-3">
      <p className="font-medium">{label}</p>
      <Totals list={list.map(m => m.transaction)} />
      {list[0].budgets && <p className="text-gray-600">{list[0].budgets}</p>}
    </div>)}
    {kept > 0 && <p>{transactions(kept)} keep {kept === 1 ? 'its' : 'their'} category</p>}
    {created.length > 0 && <p>New {created.length === 1 ? 'category' : 'categories'} · {created.join(', ')}</p>}
    <p>{left > 0 ? `${transactions(left)} still ${left === 1 ? 'needs' : 'need'} review` : 'Nothing left to review'}</p>
  </>
}
