import { CalendarClock, ChartColumnIncreasing, ChartPie, ChevronRight, ReceiptText, type LucideIcon } from 'lucide-react'
import type { ReactNode } from 'react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { absDecimal, subDecimal } from '../../lib/decimal'
import { currentMonth, monthLabel, rangeLabel } from '../../lib/month'
import { num } from '../../lib/money'
import type { DateSpan } from '../../lib/period'
import { spendingHref } from '../../lib/spendingLink'
import { todayISO } from '../../lib/today'
import type { BudgetSpend } from '../../types/budget'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryIcon } from '../CategoryIcon'
import { DetailLine } from '../DetailLine'
import { DetailLink } from '../DetailLink'
import { RowLink } from '../RowLink'
import { DetailSheet } from './DetailSheet'
import { type Fact, notable, spendingChange, upcoming } from './notable'
import { type PeriodView, whileLoading } from './view'

// Summary says in up to three lines what stands out, and each line opens what
// is behind it. On an ordinary day there is nothing to say and it is not there.
export function Summary({ data, view, onCompare, onUpcoming }: {
  data: InsightsData
  view: PeriodView
  onCompare: (categoryID: number | null) => void
  onUpcoming: () => void
}) {
  const facts = notable(data, view, todayISO())
  if (facts.length === 0) return null
  return (
    <section aria-label="What stands out" className={`card ${whileLoading(view)}`}>
      <ul className="py-0.5 md:flex md:py-0">
        {/* A phone keeps room for net worth and cash flow on its first screen. */}
        {facts.map((fact) => (
          <li key={fact.kind} className="min-w-0 border-line not-first:border-t max-md:mx-3 max-md:nth-[n+3]:hidden md:my-4 md:flex-1 md:not-first:border-t-0 md:not-first:border-l">
            <Line fact={fact} data={data} onCompare={onCompare} onUpcoming={onUpcoming} />
          </li>
        ))}
      </ul>
    </section>
  )
}

function Line({ fact, data, onCompare, onUpcoming }: {
  fact: Fact
  data: InsightsData
  onCompare: (categoryID: number | null) => void
  onUpcoming: () => void
}) {
  const currency = data.net_worth_currency
  if (fact.kind === 'spending') {
    return (
      <Row icon={ChartColumnIncreasing} color="var(--color-accent)" onOpen={() => onCompare(fact.most.category_id)}
        title={<><AmountDisplay amount={absDecimal(fact.change)} currency={currency} /> {num(fact.change) > 0 ? 'more' : 'less'} spent</>}
        sub={<>{fact.most.name} <AmountDisplay amount={fact.most.change} currency={currency} showPlus /> vs {fact.than}</>} />
    )
  }
  if (fact.kind === 'budget') {
    const { budget } = fact
    return (
      <Row icon={ChartPie} color="var(--color-warn)" to={budgetHref(budget, data)}
        title={<>{data.categories.get(budget.category_id)?.name ?? 'A budget'} is <AmountDisplay amount={fact.over} currency={budget.currency} /> over</>}
        sub={<>{budgetName(budget)} · <AmountDisplay amount={budget.available} currency={budget.currency} /></>} />
    )
  }
  const { from, to } = upcoming(todayISO())
  const count = `${fact.charges.length} ${fact.charges.length === 1 ? 'charge' : 'charges'}`
  return (
    <Row icon={CalendarClock} color="var(--color-gain)" onOpen={onUpcoming}
      title={fact.total == null ? `${count} expected` : <><AmountDisplay amount={fact.total} currency={currency} /> expected</>}
      sub={`${fact.total == null ? 'Estimated' : `${count} estimated`} · ${rangeLabel(from, to)}`} />
  )
}

const budgetName = (b: BudgetSpend) =>
  b.period === 'monthly' ? `${monthLabel(b.period_start.slice(0, 7)).split(' ')[0]} budget` : b.period === 'weekly' ? 'This week’s budget' : 'This year’s budget'

function budgetHref(b: BudgetSpend, data: InsightsData) {
  const params = new URLSearchParams()
  if (b.period === 'monthly' && b.period_start.slice(0, 7) < currentMonth()) params.set('month', b.period_start.slice(0, 7))
  params.set('budget', String(b.budget_id))
  return `${data.scope === 'household' ? '/h/budgets' : '/budgets'}?${params}`
}

function Row({ icon: Icon, color, title, sub, to, onOpen }: { icon: LucideIcon; color: string; title: ReactNode; sub: ReactNode } & ({ to: string; onOpen?: never } | { to?: never; onOpen: () => void })) {
  const look = 'flex w-full items-center gap-2.5 rounded-md py-2 text-left hover:bg-muted md:gap-3 md:px-4 md:py-0.5 md:hover:bg-transparent'
  const content = (
    <>
      <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-[0.625rem]" style={{ background: `color-mix(in srgb, ${color} 12%, transparent)`, color }}>
        <Icon size={16} />
      </span>
      <span className="min-w-0 flex-1">
        <strong className="block text-[0.8125rem] font-semibold leading-snug tracking-[-0.015em] text-ink">{title}</strong>
        <small className="block text-xs text-sub md:mt-0.5">{sub}</small>
      </span>
      <ChevronRight size={16} className="shrink-0 text-soft" aria-hidden="true" />
    </>
  )
  return to != null ? <DetailLink to={to} className={look}>{content}</DetailLink> : <button type="button" onClick={onOpen} className={look}>{content}</button>
}

// CompareDetail sets one category's spending beside the days before, and shows
// how much of the whole change it explains.
export function CompareDetail({ data, view, categoryID, onClose }: { data: InsightsData; view: PeriodView; categoryID: number | null; onClose: () => void }) {
  const spending = spendingChange(view, data)
  // A top-level group explains its whole subtotal; a child opened from an
  // older link stays exact. The link to either period follows the same scope.
  const group = spending?.categories.find((c) => c.category_id === categoryID)
  const member = group ? null : spending?.categories.flatMap((c) => c.children).find((c) => c.category_id === categoryID) ?? null
  const category = group ?? member
  const { period } = view
  if (!spending || !category || !period.previous) return null
  const currency = data.net_worth_currency
  const most = Math.max(num(category.amount), num(category.before), 0)
  const subcategoryIDs = group?.target.subcategoryIDs
  // A household has no list of transactions to show.
  const behind = (days: DateSpan, amount: string) =>
    data.scope === 'personal' && num(amount) !== 0
      ? spendingHref({ start: days.from, end: days.to, categoryID, ...(subcategoryIDs?.length ? { subcategoryIDs } : {}) })
      : undefined
  const bar = (days: DateSpan & { label: string }, amount: string, color: string) => {
    const to = behind(days, amount)
    return (
      <li className="flex items-center gap-2 py-2 text-[0.8125rem]">
        <div className="min-w-0 flex-1">
          <div className="flex justify-between gap-3"><span className="text-sub">{days.label}</span><AmountDisplay amount={amount} currency={currency} className="font-medium text-ink" /></div>
          <div className="meter mt-1.5"><span className={color} style={{ width: `${most > 0 ? (Math.max(num(amount), 0) / most) * 100 : 0}%` }} /></div>
        </div>
        {to && <RowLink to={to} label={`Transactions of ${days.label}`} />}
      </li>
    )
  }
  const current = behind(period, category.amount)
  return (
    <DetailSheet title={category.name} onClose={onClose}>
      <div className={`sheet-body ${whileLoading(view)}`} aria-busy={view.loading}>
        <div className="mb-4 flex items-center gap-3">
          <CategoryIcon category={categoryID == null ? null : data.categories.get(categoryID)} size={42} />
          <div>
            <div className="text-[1.75rem] font-semibold leading-tight tracking-[-0.045em] text-ink"><AmountDisplay amount={category.amount} currency={currency} headline /></div>
            <div className="text-xs text-sub">{period.label}</div>
          </div>
        </div>
        <ul>
          {bar(period, category.amount, '')}
          {bar(period.previous, category.before, 'bg-soft')}
        </ul>
        <dl className="mt-3 border-t border-line pt-2 text-[0.8125rem]">
          <DetailLine label={`Change in ${category.name}`}><AmountDisplay amount={category.change} currency={currency} showPlus /></DetailLine>
          <DetailLine label="Other categories"><AmountDisplay amount={subDecimal(spending.change, category.change!)} currency={currency} showPlus /></DetailLine>
          <DetailLine label="Total spending change"><AmountDisplay amount={spending.change} currency={currency} showPlus /></DetailLine>
          <DetailLine label="Total spending"><AmountDisplay amount={spending.total} currency={currency} /></DetailLine>
        </dl>
      </div>
      {current && (
        <div className="sheet-foot">
          <DetailLink to={current} className="btn btn-primary"><ReceiptText size={16} /> View transactions</DetailLink>
        </div>
      )}
    </DetailSheet>
  )
}
