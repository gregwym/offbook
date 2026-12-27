import type { ReactNode } from 'react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { addDecimal } from '../../lib/decimal'
import { categoryChanges, totalFlow } from '../../lib/cashFlow'
import { num, share } from '../../lib/money'
import type { PeriodChoice } from '../../lib/period'
import { spendingHref } from '../../lib/spendingLink'
import { AmountDisplay } from '../AmountDisplay'
import { CardFoot, CardHeader } from '../CardHeader'
import { CategoryIcon } from '../CategoryIcon'
import { Donut } from '../charts/Donut'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { RowLink } from '../RowLink'
import { Segmented } from '../Segmented'
import { DetailSheet } from './DetailSheet'
import { PeriodFailed } from './PeriodFailed'
import { ReportsLink } from './ReportsLink'
import { comparable, type PeriodView, SPENDING_VIEWS, type SpendingView, whileLoading } from './view'

type Props = { data: InsightsData; view: PeriodView; tab: SpendingView; onTab: (tab: SpendingView) => void }

export function SpendingCard({ onOpen, ...props }: Props & { onOpen: () => void }) {
  const { view, tab, onTab } = props
  const count = view.report?.categories?.length ?? 0
  return (
    <section aria-label="Spending" aria-busy={view.loading} className={`card card-pad flex flex-col ${whileLoading(view)}`}>
      <CardHeader
        title="Spending"
        detail={{ label: 'Spending details', onOpen }}
      >
        <Segmented label="Spending view" value={tab} options={SPENDING_VIEWS} onChange={onTab} />
      </CardHeader>
      <Body {...props} onMore={onOpen} />
      <CardFoot>
        <span>{view.period.label}</span>
        {tab === 'categories' && count > 0 && <span>{count} {count === 1 ? 'category' : 'categories'}</span>}
      </CardFoot>
    </section>
  )
}

export function SpendingDetail({ onClose, picker, choice, ...props }: Props & { picker: ReactNode; choice: PeriodChoice; onClose: () => void }) {
  const { data, view, tab, onTab } = props
  const total = totalOf(view)
  const reportView = tab === 'merchants'
    ? { groupBy: 'merchant' as const, chart: 'rank' as const }
    : tab === 'trend'
      ? { groupBy: 'category' as const, chart: 'trend' as const }
      : { groupBy: 'category' as const, chart: 'donut' as const }
  return (
    <DetailSheet
      title="Spending"
      sub={view.period.label}
      onClose={onClose}
      size="lg"
      headerExtra={
        <div className="mt-3 space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            {picker}
            <ReportsLink
              scope={data.scope}
              choice={choice}
              tab="spending"
              groupBy={reportView.groupBy}
              chart={reportView.chart}
            />
          </div>
          <Segmented label="Spending view" value={tab} options={SPENDING_VIEWS} onChange={onTab} />
        </div>
      }
    >
      <div className={`sheet-body ${whileLoading(view)}`} aria-busy={view.loading}>
        {tab === 'categories' && total && (
          <div className="mb-3 flex items-center gap-3">
            <div className="flex-1">
              <div className="text-xs text-sub">Total spent</div>
              <div className="text-[1.75rem] font-semibold leading-tight tracking-[-0.045em] text-ink"><AmountDisplay amount={total} currency={data.net_worth_currency} headline /></div>
            </div>
            {data.scope === 'personal' && <RowLink to={spendingHref({ start: view.period.from, end: view.period.to })} label={`${view.period.label} spending transactions`} />}
          </div>
        )}
        <Body {...props} />
      </div>
    </DetailSheet>
  )
}

// The period's spending: the cash flow total, else what the categories add up to.
function totalOf({ report }: PeriodView): string | null {
  if (report?.flow?.length) return totalFlow(report.flow).outflow
  return report?.categories?.length ? report.categories.reduce((sum, r) => addDecimal(sum, r.amount), '0') : null
}

// The card shows the first few rows and onMore opens the rest.
function Body({ data, view, tab, onMore }: Props & { onMore?: () => void }) {
  const brief = onMore != null
  const { report } = view
  if (!report) return <p className="empty" role="status">Loading…</p>
  const rows = tab === 'merchants' ? report.merchants : report.categories
  if (!rows) return <PeriodFailed view={view} what="spending" />
  return (
    <>
      {(rows.some((r) => !r.complete) || (tab === 'categories' && report.flow?.some((s) => !s.complete))) && <PartialSpendingNote />}
      {tab === 'trend' ? (
        <Changes data={data} view={view} brief={brief} />
      ) : rows.length === 0 ? (
        <p className="empty">No spending in these days.</p>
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

type Rows = { data: InsightsData; view: PeriodView }

// behind links the transactions a figure sums (#571); household spending has
// no list to show.
const behind = ({ data, view }: Rows, part: { categoryID?: number | null; merchant?: string }) =>
  data.scope === 'personal' ? spendingHref({ start: view.period.from, end: view.period.to, ...part }) : undefined

function CategoryDonut({ data, view, onMore }: Rows & { onMore: () => void }) {
  const rows = view.report!.categories!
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
  const rows = view.report!.categories!
  const spent = rows.reduce((sum, r) => sum + Math.max(num(r.amount), 0), 0)
  const most = rows.reduce((max, r) => Math.max(max, num(r.amount)), 0)
  return (
    <ul>
      {rows.map((r) => (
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
  const merchants = view.report!.merchants!
  const rows = brief ? merchants.slice(0, 5) : merchants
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

// Changes lists what each category did against the days before, the largest
// move first.
function Changes({ data, view, brief }: Rows & { brief: boolean }) {
  const { previous } = view.period
  if (!previous) return <p className="empty">All time has no earlier days to compare with.</p>
  if (data.flows_from == null || data.flows_from > previous.from) return <p className="empty">No history to compare with for {previous.label}.</p>
  const before = comparable(view, data)
  if (!before) return <PeriodFailed view={view} what="the comparison" />
  const all = categoryChanges(view.report!.categories!, before.categories)
  if (all.length === 0) return <p className="empty">No spending in either period.</p>
  return (
    <>
      <ul aria-label={`Change from ${previous.label}`} className="mt-2 divide-y divide-line">
        {(brief ? all.slice(0, 5) : all).map((c) => (
          <li key={c.category_id ?? 'none'} className="flex min-h-11 items-center gap-2.5 py-2 text-[0.8125rem]">
            <span className="min-w-0 flex-1 truncate text-body">{c.name}</span>
            <span className="shrink-0 text-right">
              <AmountDisplay amount={c.amount} currency={data.net_worth_currency} className="block font-medium text-ink" />
              {c.change != null && <span className="text-xs text-sub"><AmountDisplay amount={c.change} currency={data.net_worth_currency} showPlus /> <Percent change={c.change} before={c.before} /></span>}
            </span>
            {data.scope === 'personal' && <RowLink to={behind({ data, view }, { categoryID: c.category_id })!} label={`${c.name} transactions`} />}
          </li>
        ))}
      </ul>
      <p className="mt-3 text-xs text-sub">Compared with {previous.label}.</p>
    </>
  )
}

function Percent({ change, before }: { change: string; before: string }) {
  const [moved, base] = [num(change), num(before)]
  if (base === 0) return moved > 0 ? <>new</> : null
  if (base < 0 || Math.round((moved / base) * 100) === 0) return null
  return <span className={moved > 0 ? 'text-loss' : 'text-gain'}>{moved > 0 ? '▲' : '▼'} {Math.abs((moved / base) * 100).toFixed(0)}%</span>
}
