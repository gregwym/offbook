import type { ReactNode } from 'react'
import type { DepthKey, InsightsData } from '../../hooks/useScopedInsights'
import { addDecimal } from '../../lib/decimal'
import { num, share } from '../../lib/money'
import { rangeLabel } from '../../lib/month'
import { spendingHref } from '../../lib/spendingLink'
import type { CategoryTrendItem } from '../../types/dashboard'
import { AmountDisplay } from '../AmountDisplay'
import { CardFoot, CardHeader } from '../CardHeader'
import { CategoryIcon } from '../CategoryIcon'
import { Donut } from '../charts/Donut'
import { ModalShell } from '../ModalShell'
import { MonthStepper } from '../MonthStepper'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { RowLink } from '../RowLink'
import { Segmented } from '../Segmented'
import { MonthFailed } from './MonthFailed'
import type { MonthView } from './useMonthView'

const VIEWS = [
  { value: 'categories', label: 'Categories' },
  { value: 'merchants', label: 'Merchants' },
  { value: 'trend', label: 'Trend' },
] as const
export type SpendingView = (typeof VIEWS)[number]['value']
const LOADS: Record<SpendingView, DepthKey> = { categories: 'by_category', merchants: 'top_merchants', trend: 'category_trend' }

type Props = { data: InsightsData; view: MonthView; tab: SpendingView; onTab: (tab: SpendingView) => void }

export function SpendingCard({ onOpen, ...props }: Props & { onOpen: () => void }) {
  const { view, tab, onTab } = props
  return (
    <section aria-label="Spending" className="card card-pad flex flex-col">
      <CardHeader
        title="Spending"
        detail={{ label: 'Spending details', onOpen }}
      >
        <Segmented label="Spending view" value={tab} options={VIEWS} onChange={onTab} />
      </CardHeader>
      <Body {...props} onMore={onOpen} />
      <CardFoot>
        <MonthStepper month={view.month} onChange={view.setMonth} label="Spending month" className="-ml-2" />
        {tab === 'categories' && view.categories.length > 0 && <span>{view.categories.length} {view.categories.length === 1 ? 'category' : 'categories'}</span>}
      </CardFoot>
    </section>
  )
}

export function SpendingDetail({ onClose, ...props }: Props & { onClose: () => void }) {
  const { data, view, tab, onTab } = props
  const total = totalOf(view)
  return (
    <ModalShell
      title="Spending"
      sub={rangeLabel(view.period.from, view.period.to)}
      onClose={onClose}
      dismissable
      size="lg"
      headerExtra={
        <div className="mt-3 flex flex-wrap items-center justify-between gap-2">
          <Segmented label="Spending view" value={tab} options={VIEWS} onChange={onTab} />
          <MonthStepper month={view.month} onChange={view.setMonth} label="Spending month" />
        </div>
      }
    >
      <div className="sheet-body">
        {tab === 'categories' && total && (
          <div className="mb-3 flex items-center gap-3">
            <div className="flex-1">
              <div className="text-xs text-sub">Total spent</div>
              <div className="text-[1.75rem] font-semibold leading-tight tracking-[-0.045em] text-ink"><AmountDisplay amount={total} currency={data.net_worth_currency} headline /></div>
            </div>
            {data.scope === 'personal' && <RowLink to={spendingHref({ start: view.period.from, end: view.period.to })} label={`${view.label} spending transactions`} />}
          </div>
        )}
        <Body {...props} />
      </div>
    </ModalShell>
  )
}

// The month's spending: its total when the server sent one, else what the categories add up to.
function totalOf(view: MonthView): string | null {
  if (view.totals) return view.totals.outflow
  return view.categories.length ? view.categories.reduce((sum, r) => addDecimal(sum, r.amount), '0') : null
}

// The card shows the first few rows and onMore opens the rest.
function Body({ data, view, tab, onMore }: Props & { onMore?: () => void }) {
  const brief = onMore != null
  if (view.failed(LOADS[tab])) return <MonthFailed view={view} what="spending" />
  if (view.waiting(LOADS[tab])) return <p className="empty" role="status">Loading…</p>
  const rows = { categories: view.categories, merchants: view.merchants, trend: view.trend }[tab]
  return (
    <>
      {(rows.some((r) => r.complete === false) || (tab === 'categories' && view.totals?.complete === false)) && <PartialSpendingNote />}
      {tab === 'trend' ? (
        <Trend data={data} view={view} brief={brief} />
      ) : rows.length === 0 ? (
        <p className="empty">No spending {view.month ? `in ${view.label}` : 'in this period yet'}.</p>
      ) : tab === 'merchants' ? (
        <Merchants data={data} view={view} brief={brief} />
      ) : onMore ? (
        <CategoryDonut data={data} view={view} onMore={onMore} />
      ) : (
        <Categories data={data} view={view} />
      )}
    </>
  )
}

type Rows = { data: InsightsData; view: MonthView }

// behind links the transactions a figure sums (#571); household spending has
// no list to show.
const behind = ({ data, view }: Rows, part: { categoryID?: number | null; merchant?: string }) =>
  data.scope === 'personal' ? spendingHref({ start: view.period.from, end: view.period.to, ...part }) : undefined

function CategoryDonut({ data, view, onMore }: Rows & { onMore: () => void }) {
  const rows = view.categories
  // The ring keeps six parts: the five largest, and the rest together.
  const own = rows.length > 6 ? rows.slice(0, 5) : rows
  const rest = rows.slice(own.length)
  return (
    <Donut
      totalLabel="Total spent"
      total={totalOf(view) ?? '0'}
      currency={data.net_worth_currency}
      slices={[
        ...own.map((r) => ({ key: String(r.category_id), name: r.name, amount: r.amount, note: num(r.amount) < 0 && <Refund />, to: behind({ data, view }, { categoryID: r.category_id }) })),
        ...(rest.length ? [{ key: 'rest', name: `${rest.length} others`, amount: rest.reduce((sum, r) => addDecimal(sum, r.amount), '0'), onOpen: onMore }] : []),
      ]}
    />
  )
}

const Refund = () => <span className="block text-xs font-normal text-sub">net refund</span>

function Categories({ data, view }: Rows) {
  const spent = view.categories.reduce((sum, r) => sum + Math.max(num(r.amount), 0), 0)
  const most = view.categories.reduce((max, r) => Math.max(max, num(r.amount)), 0)
  return (
    <ul>
      {view.categories.map((r) => (
        <BarRow
          key={r.category_id ?? 'none'}
          icon={<CategoryIcon category={r.category_id == null ? null : data.categories.get(r.category_id)} />}
          name={r.name}
          to={behind({ data, view }, { categoryID: r.category_id })}
          fill={num(r.amount) / (most || 1)}
          side={<><AmountDisplay amount={r.amount} currency={data.net_worth_currency} className="font-medium text-ink" />{num(r.amount) < 0 ? <Refund /> : <span className="ml-2 text-xs">{share(num(r.amount), spent)}</span>}</>}
        />
      ))}
    </ul>
  )
}

function Merchants({ data, view, brief }: Rows & { brief: boolean }) {
  const rows = brief ? view.merchants.slice(0, 5) : view.merchants
  const most = num(rows[0]?.amount ?? '0')
  return (
    <ul aria-label="Top merchants" className={brief ? 'mt-3' : ''}>
      {rows.map((m) => (
        <BarRow
          key={m.merchant}
          name={m.merchant}
          beside={`×${m.count}`}
          to={behind({ data, view }, { merchant: m.merchant })}
          fill={num(m.amount) / (most || 1)}
          side={<AmountDisplay amount={m.amount} currency={data.net_worth_currency} className="font-medium text-ink" />}
        />
      ))}
    </ul>
  )
}

// BarRow is one part of the spending.
function BarRow({ icon, name, beside, to, fill, side }: { icon?: ReactNode; name: string; beside?: string; to?: string; fill: number; side: ReactNode }) {
  return (
    <li className="flex items-center gap-2.5 py-2 text-[0.8125rem]">
      {icon}
      <div className="min-w-0 flex-1">
        <div className="flex items-baseline justify-between gap-3">
          <span className="min-w-0 truncate text-body">
            {name}
            {beside && <span className="ml-1.5 text-xs text-sub">{beside}</span>}
          </span>
          <span className="shrink-0 text-right text-sub">{side}</span>
        </div>
        <div className="meter mt-1.5"><span style={{ width: `${Math.max(fill, 0) * 100}%` }} /></div>
      </div>
      {to && <RowLink to={to} label={`${name} transactions`} />}
    </li>
  )
}

// Trend compares the month with the average of the months before it (#367).
// The average spans only months since the book's first activity (#692).
function Trend({ data, view, brief }: Rows & { brief: boolean }) {
  const items = brief ? view.trend.slice(0, 5) : view.trend
  const averaged = items.reduce((most, c) => Math.max(most, c.trailing_months ?? 0), 0)
  // The month in progress is month-to-date (#695); every row shares it.
  const partial = items.find((c) => c.partial_month && c.elapsed_days && c.days_in_month)
  if (items.length === 0) return <p className="empty">Not enough history yet.</p>
  if (averaged === 0) return <p className="empty">No earlier month to compare with yet — this is the first month with activity.</p>
  return (
    <>
      <ul aria-label={`${view.label} vs. average`} className="mt-2 divide-y divide-line">
        {items.map((c) => (
          <li key={c.category_id ?? 'none'} className="flex min-h-11 items-center gap-2.5 py-2 text-[0.8125rem]">
            <span className="min-w-0 flex-1 truncate text-body">{c.name}</span>
            <MiniBars months={c.months} />
            <AmountDisplay amount={c.this_month} currency={data.net_worth_currency} className="font-medium text-ink" />
            <span className="w-20 shrink-0 text-right text-xs"><Compared item={c} averaged={averaged} /></span>
            {data.scope === 'personal' && <RowLink to={behind({ data, view }, { categoryID: c.category_id })!} label={`${c.name} transactions`} />}
          </li>
        ))}
      </ul>
      <p className="mt-3 text-xs text-sub">
        {partial
          ? <>So far vs. typical by this date: the average of the previous {monthCount(averaged)}, scaled to {partial.elapsed_days} of {partial.days_in_month} days.</>
          : <>Compared with the average of the previous {monthCount(averaged)}.</>}
      </p>
    </>
  )
}

function MiniBars({ months }: { months: CategoryTrendItem['months'] }) {
  const values = months.map((m) => Math.max(num(m.amount), 0))
  const most = Math.max(...values, 0)
  if (most <= 0) return null
  return (
    <span aria-hidden="true" className="flex h-6 shrink-0 items-end gap-0.5 max-sm:hidden">
      {values.map((v, i) => (
        <span key={i} className={`w-1.5 rounded-[2px] ${i === values.length - 1 ? 'bg-chart' : 'bg-spending/55'}`} style={{ height: `${Math.max((v / most) * 100, 6)}%` }} />
      ))}
    </span>
  )
}

function Compared({ item: c, averaged }: { item: CategoryTrendItem; averaged: number }) {
  const spent = num(c.this_month)
  const average = num(c.trailing_average)
  // Month in progress (#695): compare month-to-date with the average
  // pro-rated to today, not with a full month.
  const base = c.partial_month && c.expected_by_now != null ? num(c.expected_by_now) : average
  if (c.complete === false) return null
  if (average === 0) return spent > 0 ? <span className="text-sub" title={`No spending here in the previous ${monthCount(averaged)}`}>new</span> : null
  if (c.partial_month && spent === 0) return <span className="text-sub" title="No spending here yet this month">nothing yet</span>
  if (base <= 0) return null
  const delta = ((spent - base) / base) * 100
  if (Math.abs(delta) < 1) return <span className="text-sub">on pace</span>
  return <span className={delta > 0 ? 'text-loss' : 'text-gain'}>{delta > 0 ? '▲' : '▼'} {Math.abs(delta).toFixed(0)}%</span>
}

const monthCount = (n: number) => (n === 1 ? 'month' : `${n} months`)
