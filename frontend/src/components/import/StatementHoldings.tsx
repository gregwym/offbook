import type { ReactNode } from 'react'
import { AlertTriangle } from 'lucide-react'
import { quantityText } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { BalancePlan } from './BalancePlan'
import type { ImportResult, ReconcileEffect } from '../../types/transaction'

// Only a first difference can be posted as an opening during import.
// money=true renders the adjustment as an amount in the account currency (the
// closing balance); otherwise it is a share/unit quantity delta (a position).
function describeEffect(effect: ReconcileEffect, money?: { currency?: string }): ReactNode {
  if (Number(effect.adjustment) === 0) return 'Already matches your ledger — nothing to write'
  const label = effect.kind === 'opening_balance' ? 'Opening balance' : 'Difference for review (no entry)'
  if (money) {
    return (
      <>
        {label} <AmountDisplay amount={effect.adjustment} currency={money.currency} signed />
      </>
    )
  }
  return `${label} ${Number(effect.adjustment) > 0 ? '+' : ''}${quantityText(effect.adjustment)}`
}

function effectCell(p: NonNullable<ImportResult['positions']>[number]) {
  if (p.error) return <span className="text-loss">{p.error} — skipped</span>
  if (p.unvested_explained && p.unvested_quantity) {
    return `Includes ${quantityText(p.unvested_quantity)} unvested units from this statement — not a difference`
  }
  return p.effect ? describeEffect(p.effect) : ''
}

// StatementHoldings previews the brokerage positions and closing balance the
// statement reported, with the opening or difference for review (#375).
export function StatementHoldings({ result, currency }: { result: ImportResult; currency?: string }) {
  const positions = result.positions ?? []
  const balance = result.closing_balance
  const settles = result.balance && (balance || result.balance.opening || result.balance.adjustments)
  if (positions.length === 0 && !balance && !settles) return null
  return (
    <section aria-label="Statement holdings" className="space-y-2 rounded-lg border border-line p-3">
      <h3 className="text-sm font-medium text-ink">{positions.length > 0 ? 'Holdings & balance' : 'Balance'} from this {result.source === 'csv' ? 'file' : 'statement'}</h3>
      {balance && (
        <p className="text-sm text-body">
          Closing balance <AmountDisplay amount={balance.reported} currency={currency} signed /> as of{' '}
          <DateDisplay value={balance.as_of} />
          {result.balance
            ? result.mapping?.balance && <span className="text-sub">, from the “{result.mapping.balance}” column</span>
            : <> — <span className="text-sub">{describeEffect(balance.effect, { currency })}</span></>}
        </p>
      )}
      {result.balance && <BalancePlan plan={result.balance} currency={currency} />}
      {positions.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="table-head">
              <tr>
                <th className="py-1 pr-3 font-medium">Holding</th>
                <th className="hidden py-1 pr-3 text-right font-medium sm:table-cell">Quantity</th>
                <th className="hidden py-1 font-medium sm:table-cell">Ledger effect</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {positions.map((p) => (
                <tr key={p.line} className={p.error ? 'bg-loss-wash/40' : p.needs_review ? 'bg-warn-wash/50' : undefined}>
                  <td className="py-1 pr-3 text-body">
                    <span className="font-medium">{p.symbol}</span>
                    {p.asset_status === 'new' && (
                      <span className="badge badge-accent ml-2 border-accent/35 bg-tint text-accent">
                        new asset
                      </span>
                    )}
                    {p.unvested_quantity && Number(p.unvested_quantity) !== 0 && (
                      <span className="ml-2 text-xs text-sub">Unvested {quantityText(p.unvested_quantity)}</span>
                    )}
                    {p.needs_review && !p.error && (
                      <span title={`low confidence: ${(p.confidence * 100).toFixed(0)}%`} className="ml-1.5 text-warn">
                        <AlertTriangle size={13} className="inline" />
                      </span>
                    )}
                    <div className="mt-0.5 break-words text-xs text-sub sm:hidden">
                      {!p.error && <span className="tabular-nums text-body">Qty {quantityText(p.quantity)} · </span>}
                      {effectCell(p)}
                    </div>
                  </td>
                  <td className="hidden whitespace-nowrap py-1 pr-3 text-right tabular-nums text-body sm:table-cell">
                    {p.error ? '' : quantityText(p.quantity)}
                  </td>
                  <td className="hidden py-1 text-sub sm:table-cell">{effectCell(p)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
