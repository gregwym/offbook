import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { subDecimal } from '../../lib/decimal'
import { differencesToShow } from '../../lib/statementDifferences'
import type { BalanceChange, BalanceMove, StatementDifference } from '../../types/transaction'

// BalancePlan shows what a statement does to the balance of a bank or card
// account. The system decides all of it, so there is nothing to choose.
// owed shows a debt as a positive amount, as the statement form does.
export function BalancePlan({ plan, currency, owed }: { plan: BalanceChange; currency?: string; owed?: boolean }) {
  const money = (amount: string) => <AmountDisplay amount={owed ? subDecimal('0', amount) : amount} currency={currency} />
  const from = (move: BalanceMove) => move.before === '0' ? null : <span className="text-sub">{money(move.before)} → </span>
  return (
    <dl className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-4 gap-y-1 text-sm">
      <dt className="font-medium text-ink">Account balance</dt>
      <dd className="text-right font-medium text-ink">
        {plan.before === plan.after ? <>{money(plan.after)} <span className="font-normal text-sub">(unchanged)</span></> : <>{money(plan.before)} → {money(plan.after)}</>}
      </dd>
      {plan.opening && <>
        <dt className="text-sub">Opening balance · <span className="whitespace-nowrap"><DateDisplay value={plan.opening.day} /></span></dt>
        <dd className="text-right text-body">{from(plan.opening)}{money(plan.opening.after)}</dd>
      </>}
      {plan.adjustments?.map((move) => <div key={move.day} className="contents">
        <dt className="text-sub">Adjustment · <span className="whitespace-nowrap"><DateDisplay value={move.day} /></span></dt>
        <dd className="text-right text-body">
          {move.after === '0' ? <><span className="text-sub">{money(move.before)}</span> removed</> : <>{from(move)}{money(move.after)}</>}
        </dd>
      </div>)}
      {plan.adjustments?.some((move) => move.after !== '0') && (
        <dd className="col-span-2 text-xs text-sub">An adjustment covers what the transactions before that statement do not explain. It changes by itself when you add what is missing.</dd>
      )}
      {differencesToShow(plan.differences).map((d, i) => (
        <dd key={`${d.day}-${d.kind}-${i}`} className="col-span-2 text-xs text-warn">
          <StatementDifferenceLine d={d} currency={currency} owed={owed} />
        </dd>
      ))}
    </dl>
  )
}

// StatementDifferenceLine states which printed statement balance the ledger
// does not add up to, and by how much.
export function StatementDifferenceLine({ d, currency, owed }: { d: StatementDifference; currency?: string; owed?: boolean }) {
  const money = (amount: string) => <AmountDisplay amount={owed ? subDecimal('0', amount) : amount} currency={currency} />
  if (d.deferred) return <span>Once the earlier files are saved, this will be checked again.</span>
  return (
    <span>
      {d.missing_from && d.missing_to && <>No statement covers <DateDisplay value={d.missing_from} /> to <DateDisplay value={d.missing_to} />. </>}
      On <DateDisplay value={d.day} /> the statement reports {money(d.reported)} while your ledger has {money(d.ledger)} (difference {money(d.difference)}).
    </span>
  )
}
