import { CheckCircle2 } from 'lucide-react'
import { isZero } from '../../lib/decimal'
import { quantityText } from '../../lib/money'
import type { ImportResult } from '../../types/transaction'
import { HIDDEN_WHEN_PROVEN } from './statementIssues'
import { AmountDisplay } from '../AmountDisplay'
import { Pill } from './parts'
import { MoneyTotals } from './SignCheck'
import { driftingAssets, sortLines } from './decisions'
import type { signTotals } from './signTotals'

// PreviewResult opens a preview: what the import brings, what it does to
// today's balances and how much is left to decide.
export function PreviewResult({ result, currency = '', portfolio, open, totals }: {
  result: ImportResult
  currency?: string
  // An investment account's balances follow its entries.
  portfolio: boolean
  open: number
  totals?: ReturnType<typeof signTotals>
}) {
  const needsActivity = result.rows.filter((row) => row.needs_activity).length
  const stuck = sortLines(result, {}).stuck.length
  const skipped = result.error_count - needsActivity + stuck
  const waiting = result.rows.filter((row) => row.status === 'review').length - stuck
  // Holdings that a statement opens are new balances too. They have their own list.
  const opens = [result.closing_balance, ...(result.positions ?? [])].some((v) => v?.effect?.kind === 'opening_balance' && !isZero(v.effect.adjustment))
  const drifting = driftingAssets(result, currency)
  const unread = result.review_count ?? 0
  // Source-check sentences are hints once the printed totals prove the rows.
  const proven = result.reconciled === true && result.totals_prove_rows === true
  const issues = (result.statement?.issues ?? []).filter((issue) => !(proven && HIDDEN_WHEN_PROVEN.has(issue.code)))
  // A file that brings nothing but skipped rows, a failed statement check or an
  // open suggestion speaks for itself.
  const settled = !(skipped > 0 && !result.new_count) && !issues.length && !result.not_listed && !result.absent
  return (
    <section aria-label="Import result" className="space-y-2 rounded-lg border border-line p-3 text-sm text-body">
      <div className="flex flex-wrap gap-2 text-xs empty:hidden">
        {result.rows.some((row) => row.status !== 'report') && <Pill className="border-gain/30 bg-gain-wash text-gain">{result.new_count} new</Pill>}
        {result.duplicate_count > 0 && <Pill className="border-stroke bg-muted text-sub">{result.duplicate_count} in your ledger already</Pill>}
        {skipped > 0 && <Pill className="border-loss/30 bg-loss-wash text-loss">{skipped} skipped</Pill>}
        {waiting + needsActivity > 0 && <Pill className="border-warn/30 bg-warn-wash text-warn">{waiting + needsActivity} waiting for you</Pill>}
      </div>
      {portfolio && (result.new_count > 0 || result.duplicate_count > 0) && (result.moved?.length
        ? <div>
          <p>Today’s balances change:</p>
          <ul className="tabular-nums">
            {result.moved.map((m) => <li key={m.symbol ?? ''} className="wrap-anywhere">
              <span className="font-medium text-ink">{m.symbol || 'Cash'}</span>{' '}
              {m.symbol ? <>{quantityText(m.before)} → {quantityText(m.after)}</> : <>
                <AmountDisplay amount={m.before} currency={currency} signed exact /> → <AmountDisplay amount={m.after} currency={currency} signed exact />
              </>}
            </li>)}
          </ul>
        </div>
        : !opens && <p>Today’s balances stay the same.</p>)}
      {drifting.length > 0 && <p className="text-warn">
        The ledger will be further from what the bank reported for {new Intl.ListFormat('en-US').format(drifting)}. See Past balances below.
      </p>}
      {totals && <MoneyTotals totals={totals} currency={currency} />}
      {open > 0 || unread > 0
        ? <p className="font-medium text-warn">
          {open > 0 && <>{open === 1 ? '1 thing' : `${open} things`} to decide below. </>}
          {unread > 0 && <>{unread === 1 ? '1 row was' : `${unread} rows were`} hard to read. Compare {unread === 1 ? 'it' : 'them'} with the original. </>}
          The rest is ready.
        </p>
        : settled && <p className="flex items-start gap-1.5 font-medium text-ink">
          <CheckCircle2 size={16} aria-hidden="true" className="mt-0.5 shrink-0 text-gain" />
          <span>Nothing to decide.{result.source === 'csv' && <span className="font-normal text-sub"> Dates, amounts and units are copied from the file, so you don’t have to check them line by line.</span>}</span>
        </p>}
    </section>
  )
}
