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
  const barClass = over ? 'bg-red-500' : warning ? 'bg-amber-500' : 'bg-indigo-500'
  const name = category?.name ?? `#${row.category_id}`
  return (
    <div className="rounded-lg border border-gray-200 bg-surface p-4 shadow-sm">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <h2 className="truncate text-base font-semibold text-gray-900">{name}</h2>
          <p className="mt-0.5 text-xs text-gray-500">
            {row.period}{row.rollover ? ' · rollover' : ''}{!row.is_active ? ' · paused' : ''}
          </p>
          {includes.length > 0 && (
            <p className="mt-0.5 text-xs text-gray-500">Includes {includes.join(', ')}</p>
          )}
        </div>
        {canMutate && (
          <div className="flex shrink-0 items-center gap-1 text-gray-400">
            {/* 40px touch targets on phones, 32px on desktop; names say which budget (#630). */}
            <button type="button" onClick={onEdit} aria-label={`Edit ${name} budget`} className="inline-flex h-10 w-10 items-center justify-center rounded hover:bg-gray-100 hover:text-gray-700 sm:h-8 sm:w-8"><Pencil size={16} /></button>
            <button type="button" onClick={onDelete} aria-label={`Delete ${name} budget`} className="inline-flex h-10 w-10 items-center justify-center rounded hover:bg-gray-100 hover:text-red-700 sm:h-8 sm:w-8"><Trash2 size={16} /></button>
          </div>
        )}
      </div>
      <div className="mt-3 flex items-baseline justify-between text-sm">
        {spend ? <AmountDisplay amount={spend.spent} currency={currency} /> : <span className="text-gray-400">—</span>}
        <span className="text-xs text-gray-500">of <AmountDisplay amount={spend?.available ?? row.amount} currency={spend ? currency : 'USD'} /></span>
      </div>
      {spend?.spending_complete === false && <PartialSpendingNote />}
      {row.rollover && spend && Number(spend.carryover) > 0 && (
        <p className="mt-1 text-xs text-emerald-700">
          Includes <AmountDisplay amount={spend.carryover} currency={currency} /> rolled over
          {Number(row.rollover_start) > 0 ? ' (starting balance plus unspent from earlier periods)' : ' from earlier periods'}
        </p>
      )}
      <div className="mt-2 h-2 w-full overflow-hidden rounded-full bg-gray-100">
        <div className={['h-full', barClass].join(' ')} style={{ width: `${Math.min(100, Math.round(used * 100))}%` }} />
      </div>
      <div className="mt-1 flex justify-between text-xs">
        <span className={over ? 'text-red-700' : warning ? 'text-amber-700' : 'text-gray-500'}>
          {/* The share of the budget used, never "N% over": 60 of 50 is 120%
              used and 20% over, and the right-hand caption already names the
              overspend (#706). */}
          {spend ? `${Math.round(used * 100)}% used` : '—'}
        </span>
        <span className="text-gray-500">
          {!spend
            ? ''
            : Number(spend.remaining) < 0
              ? <><AmountDisplay amount={spend.remaining.replace(/^-/, '')} currency={currency} /> over budget</>
              : <><AmountDisplay amount={spend.remaining} currency={currency} /> remaining</>}
        </span>
      </div>
      {spend && (
        <div className="mt-2 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-xs">
          <span className="text-gray-400">
            {/* period_end is exclusive; rangeLabel shows the last day covered. */}
            {rangeLabel(spend.period_start, spend.period_end)}
          </span>
          {drillHref && (
            <Link to={drillHref} className="font-medium text-indigo-600 hover:text-indigo-800">
              See transactions →
            </Link>
          )}
        </div>
      )}
    </div>
  )
}
