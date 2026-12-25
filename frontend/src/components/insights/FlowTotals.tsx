import type { ReactNode } from 'react'
import type { CashFlowMonth } from '../../types/dashboard'
import { AmountDisplay } from '../AmountDisplay'

type Totals = Pick<CashFlowMonth, 'inflow' | 'outflow' | 'net' | 'complete'>

// FlowTotals are the figures of one month or quarter: the selected one, or the
// one being read in the chart below.
export function FlowTotals({ totals, label, reading = false, currency, children }: {
  totals: Totals
  label: string
  reading?: boolean
  currency?: string
  // Stands at the end of the income and spending line.
  children?: ReactNode
}) {
  return (
    <dl aria-label={`${label} totals`}>
      <div className="mt-1.5 flex flex-row-reverse items-baseline justify-end gap-2">
        <dt className={`text-xs ${reading ? 'font-semibold text-accent' : 'text-sub'}`}>net{reading && ` · ${label}`}</dt>
        <dd className="text-[1.75rem] font-semibold leading-tight tracking-[-0.045em] text-ink">
          <AmountDisplay amount={totals.net} currency={currency} showPlus headline />
        </dd>
      </div>
      <div className="mt-3 flex flex-wrap gap-x-8 gap-y-2 text-[0.8125rem]">
        <Part label="Income" color="var(--color-income)" amount={totals.inflow} currency={currency} />
        <Part label="Spending" color="var(--color-chart)" amount={totals.outflow} currency={currency} />
        {children}
      </div>
      {totals.complete === false && <p className="mt-2 text-xs text-warn">Partial totals. Transactions without an exchange rate on their date are excluded.</p>}
    </dl>
  )
}

function Part({ label, color, amount, currency }: { label: string; color: string; amount: string; currency?: string }) {
  return (
    <div>
      <dt className="flex items-center gap-1.5 text-xs text-sub"><span className="dot" style={{ background: color }} />{label}</dt>
      <dd className="mt-0.5 text-[0.9375rem] font-semibold text-ink"><AmountDisplay amount={amount} currency={currency} /></dd>
    </div>
  )
}
