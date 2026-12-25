import { Pencil, Trash2 } from 'lucide-react'
import { Link } from 'react-router-dom'
import { rangeLabel } from '../../lib/month'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { AmountDisplay } from '../AmountDisplay'
import type { BudgetRow } from '../../hooks/useScopedBudgets'
import type { Category } from '../../types/category'

type CardProps = {
  currency?: string
  row: BudgetRow
  category?: Category
  // Names of the subcategories a group budget also counts (#596).
  includes: string[]
  canMutate: boolean
  // The current period's spending drill-down (#571), when it has one.
  drillHref?: string
  onEdit: () => void
  onDelete: () => Promise<void>
}

export function BudgetCard({ row, currency, category, includes, canMutate, drillHref, onEdit, onDelete }: CardProps) {
  const spend = row.spend
  const used = spend?.pct ?? 0
  const over = used >= 1
  const warning = used >= 0.8 && !over
  const barClass = over ? 'bg-loss' : warning ? 'bg-series-3' : 'bg-chart'
  const name = category?.name ?? `#${row.category_id}`
  return (
    <div className="card card-pad">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <h2 className="truncate text-base font-semibold text-ink">{name}</h2>
          <p className="mt-0.5 text-xs text-sub">
            {row.period}{row.rollover ? ' · rollover' : ''}{!row.is_active ? ' · paused' : ''}
          </p>
          {includes.length > 0 && (
            <p className="mt-0.5 text-xs text-sub">Includes {includes.join(', ')}</p>
          )}
        </div>
        {canMutate && (
          <div className="flex shrink-0 items-center gap-1 text-soft">
            {/* 40px touch targets on phones, 32px on desktop; names say which budget (#630). */}
            <button type="button" onClick={onEdit} aria-label={`Edit ${name} budget`} className="icon-btn"><Pencil size={16} /></button>
            <button type="button" onClick={onDelete} aria-label={`Delete ${name} budget`} className="icon-btn hover:text-loss"><Trash2 size={16} /></button>
          </div>
        )}
      </div>
      <div className="mt-3 flex items-baseline justify-between text-sm">
        {spend ? <AmountDisplay amount={spend.spent} currency={currency} /> : <span className="text-soft">—</span>}
        <span className="text-xs text-sub">of <AmountDisplay amount={spend?.available ?? row.amount} currency={spend ? currency : 'USD'} /></span>
      </div>
      {spend?.spending_complete === false && <PartialSpendingNote />}
      {row.rollover && spend && Number(spend.carryover) > 0 && (
        <p className="mt-1 text-xs text-gain">
          Includes <AmountDisplay amount={spend.carryover} currency={currency} /> rolled over
          {Number(row.rollover_start) > 0 ? ' (starting balance plus unspent from earlier periods)' : ' from earlier periods'}
        </p>
      )}
      <div className="mt-2 h-2 w-full overflow-hidden rounded-full bg-muted">
        <div className={['h-full', barClass].join(' ')} style={{ width: `${Math.min(100, Math.round(used * 100))}%` }} />
      </div>
      <div className="mt-1 flex justify-between text-xs">
        <span className={over ? 'text-loss' : warning ? 'text-warn' : 'text-sub'}>
          {/* The share of the budget used, never "N% over": 60 of 50 is 120%
              used and 20% over, and the right-hand caption already names the
              overspend (#706). */}
          {spend ? `${Math.round(used * 100)}% used` : '—'}
        </span>
        <span className="text-sub">
          {!spend
            ? ''
            : Number(spend.remaining) < 0
              ? <><AmountDisplay amount={spend.remaining.replace(/^-/, '')} currency={currency} /> over budget</>
              : <><AmountDisplay amount={spend.remaining} currency={currency} /> remaining</>}
        </span>
      </div>
      {spend && (
        <div className="mt-2 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-xs">
          <span className="text-soft">
            {/* period_end is exclusive; rangeLabel shows the last day covered. */}
            {rangeLabel(spend.period_start, spend.period_end)}
          </span>
          {drillHref && (
            <Link to={drillHref} className="link">
              See transactions →
            </Link>
          )}
        </div>
      )}
    </div>
  )
}
