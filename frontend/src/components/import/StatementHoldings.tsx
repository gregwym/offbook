import type { ReactNode } from 'react'
import { AlertTriangle } from 'lucide-react'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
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
  return `${label} ${Number(effect.adjustment) > 0 ? '+' : ''}${effect.adjustment}`
}

function effectCell(p: NonNullable<ImportResult['positions']>[number]) {
  if (p.error) return <span className="text-red-600">{p.error} — skipped</span>
  return p.effect ? describeEffect(p.effect) : ''
}

// StatementHoldings previews the brokerage positions and closing balance the
// statement reported, with the opening or difference for review (#375).
export function StatementHoldings({ result, currency }: { result: ImportResult; currency?: string }) {
  const positions = result.positions ?? []
  const balance = result.closing_balance
  if (positions.length === 0 && !balance) return null
  return (
    <section aria-label="Statement holdings" className="space-y-2 rounded-md border border-gray-200 p-3">
      <h3 className="text-sm font-medium text-gray-800">Holdings &amp; balance from this statement</h3>
      {balance && (
        <p className="text-sm text-gray-700">
          Closing balance <AmountDisplay amount={balance.reported} currency={currency} signed /> as of{' '}
          <DateDisplay value={balance.as_of} /> —{' '}
          <span className="text-gray-500">{describeEffect(balance.effect, { currency })}</span>
        </p>
      )}
      {positions.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="text-xs uppercase text-gray-500">
              <tr>
                <th className="py-1 pr-3 font-medium">Holding</th>
                <th className="hidden py-1 pr-3 text-right font-medium sm:table-cell">Quantity</th>
                <th className="hidden py-1 font-medium sm:table-cell">Ledger effect</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-gray-100">
              {positions.map((p) => (
                <tr key={p.line} className={p.error ? 'bg-red-50/40' : p.needs_review ? 'bg-amber-50/50' : undefined}>
                  <td className="py-1 pr-3 text-gray-700">
                    <span className="font-medium">{p.symbol}</span>
                    {p.asset_status === 'new' && (
                      <span className="ml-2 whitespace-nowrap rounded border border-blue-300 bg-blue-50 px-1.5 py-0.5 text-xs text-blue-800">
                        new asset
                      </span>
                    )}
                    {p.needs_review && !p.error && (
                      <span title={`low confidence: ${(p.confidence * 100).toFixed(0)}%`} className="ml-1.5 text-amber-600">
                        <AlertTriangle size={13} className="inline" />
                      </span>
                    )}
                    <div className="mt-0.5 break-all text-xs text-gray-500 sm:hidden">
                      {!p.error && <span className="tabular-nums text-gray-700">Qty {p.quantity} · </span>}
                      {effectCell(p)}
                    </div>
                  </td>
                  <td className="hidden whitespace-nowrap py-1 pr-3 text-right tabular-nums text-gray-700 sm:table-cell">
                    {p.error ? '' : p.quantity}
                  </td>
                  <td className="hidden py-1 text-gray-500 sm:table-cell">{effectCell(p)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
