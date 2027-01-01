import { outflowColor, type FlowTotals as Totals } from '../../lib/cashFlow'
import { subDecimal } from '../../lib/decimal'
import { AmountDisplay } from '../AmountDisplay'

// FlowTotals are the figures of the whole period, or of the bar being read in
// the chart below. `before` is the period they are compared with.
export function FlowTotals({ totals, label, reading = false, currency, before }: {
  totals: Totals
  label: string
  reading?: boolean
  currency?: string
  before?: { flow: Totals; label: string }
}) {
  const than = before?.flow.complete && totals.complete ? before : undefined
  return (
    <dl aria-label={`${label} totals`}>
      <div className="mt-1.5 flex flex-row-reverse items-baseline justify-end gap-2">
        <dt className={`text-xs ${reading ? 'font-semibold text-accent' : 'text-sub'}`}>net{reading && ` · ${label}`}</dt>
        <dd className="text-[1.75rem] font-semibold leading-tight tracking-[-0.045em] text-ink">
          <AmountDisplay amount={totals.net} currency={currency} showPlus headline />
        </dd>
      </div>
      <div className="mt-3 flex flex-wrap gap-x-8 gap-y-2 text-[0.8125rem]">
        <Part label="Income" color="var(--color-income)" amount={totals.inflow} before={than?.flow.inflow} currency={currency} />
        <Part label="Spending" color="var(--color-chart)" amount={totals.outflow} before={than?.flow.outflow} currency={currency} />
        {totals.other_outflows?.map((item) => (
          <Part
            key={item.key}
            label={item.name}
            color={outflowColor(item.key)}
            amount={item.amount}
            before={than && (than.flow.other_outflows?.find((old) => old.key === item.key)?.amount ?? '0')}
            currency={currency}
          />
        ))}
      </div>
      {than && <p className="mt-1 text-xs text-sub">Change from {than.label}</p>}
      {!totals.complete && <p className="mt-2 text-xs text-warn">Partial totals. Transactions without an exchange rate on their date are excluded.</p>}
    </dl>
  )
}

function Part({ label, color, amount, before, currency }: { label: string; color: string; amount: string; before?: string; currency?: string }) {
  return (
    <div>
      <dt className="flex items-center gap-1.5 text-xs text-sub"><span className="dot" style={{ background: color }} />{label}</dt>
      <dd className="mt-0.5 text-[0.9375rem] font-semibold text-ink"><AmountDisplay amount={amount} currency={currency} /></dd>
      {before != null && <dd className="text-xs text-sub"><AmountDisplay amount={subDecimal(amount, before)} currency={currency} showPlus /></dd>}
    </div>
  )
}
