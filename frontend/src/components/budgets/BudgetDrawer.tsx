import { useState } from 'react'
import { Pencil, ReceiptText, Trash2 } from 'lucide-react'
import { useNavigate } from 'react-router-dom'
import { rangeLabel } from '../../lib/month'
import { useOriginState } from '../../lib/origin'
import { ActionRow } from '../ActionRow'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryIcon } from '../CategoryIcon'
import { ConfirmDialog } from '../ConfirmDialog'
import { DetailLine } from '../DetailLine'
import { ModalShell } from '../ModalShell'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { BudgetMeter } from './BudgetMeter'
import { type BudgetView, budgetName } from './budgetView'

const PERIODS = { monthly: 'Monthly', weekly: 'Weekly', annual: 'Annual' }

// BudgetDrawer is everything about one budget, and what can be done with it.
export function BudgetDrawer({ row, currency, category, includes, transactions, onEdit, onDelete, onClose }: BudgetView & {
  // The spending it counts, when there is a list to show.
  transactions?: string
  onEdit?: () => void
  onDelete?: () => Promise<void>
  onClose: () => void
}) {
  const navigate = useNavigate()
  const state = useOriginState()
  const [deleting, setDeleting] = useState(false)
  const { spend } = row
  const name = budgetName({ row, category })
  return (
    <>
      <ModalShell
        title={<span className="flex items-center gap-3"><CategoryIcon category={category} size={42} /><span className="min-w-0">{name}</span></span>}
        aria-label={`${name} budget`}
        dismissable
        onClose={onClose}
      >
        <div className="sheet-body">
          {spend && (
            <div className="mb-4">
              <div className="mb-3 flex flex-wrap items-baseline gap-x-2 text-sub">
                <span className="text-[1.75rem] font-semibold leading-tight tracking-[-0.04em] text-ink"><AmountDisplay amount={spend.spent} currency={currency} /></span>
                of <AmountDisplay amount={spend.available} currency={currency} />
              </div>
              <BudgetMeter row={row} currency={currency} />
              {spend.spending_complete === false && <PartialSpendingNote />}
            </div>
          )}
          <dl className="divide-y divide-line border-y border-line">
            <DetailLine label="Period">{PERIODS[row.period]}{!row.is_active && ' · Paused'}</DetailLine>
            {/* period_end is exclusive; rangeLabel shows the last day covered. */}
            {spend && <DetailLine label="Dates">{rangeLabel(spend.period_start, spend.period_end)}</DetailLine>}
            <DetailLine label="Limit"><AmountDisplay amount={spend?.limit ?? row.amount} currency={currency} /></DetailLine>
            {row.rollover && (
              <DetailLine label="Rolled over">
                {spend ? <AmountDisplay amount={spend.carryover} currency={currency} /> : 'On'}
                {spend && Number(spend.carryover) > 0 && (
                  <span className="block text-xs font-normal text-sub">
                    {Number(row.rollover_start) > 0 ? 'Starting balance plus unspent from earlier periods' : 'From earlier periods'}
                  </span>
                )}
              </DetailLine>
            )}
            {includes.length > 0 && <DetailLine label="Includes">{includes.join(', ')}</DetailLine>}
          </dl>
          <div className="mt-2">
            {transactions && <ActionRow icon={ReceiptText} title="Transactions" sub="What this budget counts" label={`${name} budget transactions`} onClick={() => navigate(transactions, { state })} />}
            {onEdit && <ActionRow icon={Pencil} title="Edit budget" label={`Edit ${name} budget`} onClick={onEdit} />}
          </div>
          {onDelete && (
            <button type="button" onClick={() => setDeleting(true)} aria-label={`Delete ${name} budget`} className="btn btn-ghost btn-quiet-danger mt-3 -ml-2">
              <Trash2 size={16} /> Delete budget
            </button>
          )}
        </div>
      </ModalShell>
      {deleting && onDelete && (
        <ConfirmDialog title="Delete this budget?" sub={name} onConfirm={async () => { await onDelete(); onClose() }} onClose={() => setDeleting(false)}>
          Its limit and history go away. Your transactions stay.
        </ConfirmDialog>
      )}
    </>
  )
}
