import { Fragment, useState, type ReactNode } from 'react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { useExpandedCategories } from '../../hooks/useCategoryGroups'
import {
  type CategoryChangeGroup,
  type SpendCategoryGroup,
  type SpendTarget,
  groupCategoryChanges,
  groupSpendByCategory,
} from '../../lib/categoryGroups'
import { categoryDisplayColor } from '../../lib/categoryColor'
import { addDecimal } from '../../lib/decimal'
import { totalFlow } from '../../lib/cashFlow'
import { num, share } from '../../lib/money'
import type { PeriodReport } from '../../hooks/usePeriodReport'
import { reportsHref } from '../../lib/reportLinks'
import { spendingHref } from '../../lib/spendingLink'
import { AmountDisplay } from '../AmountDisplay'
import { CardFoot, CardHeader } from '../CardHeader'
import { CategoryExpandButton, CategoryExpandSpacer } from '../CategoryExpandButton'
import { CategoryIcon } from '../CategoryIcon'
import { Donut } from '../charts/Donut'
import type { Part, Pick as SlicePick, Slice } from '../charts/SliceRows'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { RowLink } from '../RowLink'
import { Segmented } from '../Segmented'
import { PeriodFailed } from './PeriodFailed'
import { DrillDrawer, type Drill } from './DrillDrawer'
import { categoryDetailQuery, categoryPeriodHref, comparable, merchantDetailQuery, type PeriodView, SPENDING_VIEWS, type SpendingView, whileLoading } from './view'

type Props = {
  data: InsightsData
  view: PeriodView
  tab: SpendingView
  onTab: (tab: SpendingView) => void
  // Trend lists every change, not only the largest.
  every: boolean
  onEvery: (every: boolean) => void
}
type Rows = { data: InsightsData; view: PeriodView; viewKey: string }

// REPORT is the same view of the spending on Reports.
const REPORT = {
  categories: { groupBy: 'category', chart: 'donut' },
  merchants: { groupBy: 'merchant', chart: 'rank' },
  trend: { groupBy: 'category', chart: 'trend' },
} as const

export function SpendingCard({ viewKey, ...props }: Props & { viewKey: string }) {
  const { data, view, tab, onTab } = props
  const reports = reportsHref({ scope: data.scope, choice: view.choice, tab: 'spending', ...REPORT[tab] })
  const report = view.report
  const count = tab === 'categories' && report?.categories ? groupSpendByCategory(data.categories, report.categories).length : 0
  return (
    <section aria-label="Spending" aria-busy={view.loading} className={`card card-pad flex min-w-0 flex-col ${whileLoading(view)}`}>
      <CardHeader
        title="Spending"
        detail={{ label: 'Spending report', to: reports }}
      >
        <Segmented label="Spending view" value={tab} options={SPENDING_VIEWS} onChange={onTab} />
      </CardHeader>
      <Body {...props} viewKey={viewKey} reports={reports} />
      <CardFoot>
        <span>{view.period.label}</span>
        {tab === 'categories' && count > 0 && <span>{count} {count === 1 ? 'category' : 'categories'}</span>}
      </CardFoot>
    </section>
  )
}

// The period's spending: the cash flow total, else what the categories add up to.
function totalOf({ report }: PeriodView): string | null {
  if (report?.flow?.length) return totalFlow(report.flow).outflow
  return report?.categories?.length ? report.categories.reduce((sum, r) => addDecimal(sum, r.amount), '0') : null
}

// The card shows the first few rows. `reports` leads to all of them.
function Body({ data, view, tab, every, onEvery, viewKey, reports }: Props & { viewKey: string; reports: string }) {
  const { report } = view
  const [drill, setDrill] = useState<{ scope: InsightsData['scope']; value: Drill } | null>(null)
  const open = (value: Drill) => setDrill({ scope: data.scope, value })
  const openCategory = (target: SpendTarget, name: string, amount: string, days: { from: string; to: string } = view.period) =>
    open({ name, amount, query: categoryDetailQuery(days, target) })
  const openMerchant = (merchant: string, amount: string) =>
    open({ name: merchant, amount, query: merchantDetailQuery(view.period, merchant) })
  const shown = drill?.scope === data.scope ? drill.value : null
  if (!report) return <p className="empty" role="status">Loading…</p>
  const rows = tab === 'merchants' ? report.merchants : report.categories
  if (rows === undefined) return <p className="empty min-h-30 md:min-h-45" role="status">Loading…</p>
  if (rows === null) return <PeriodFailed view={view} what="spending" />
  return (
    <>
      {(rows.some((r) => !r.complete) || (tab === 'categories' && report.flow?.some((s) => !s.complete))) && <PartialSpendingNote />}
      {tab === 'trend' ? (
        <Changes data={data} view={view} viewKey={viewKey} every={every} onEvery={onEvery} onOpenCategory={openCategory} />
      ) : rows.length === 0 ? (
        <p className="empty">No spending in these days.</p>
      ) : tab === 'merchants' ? (
        <Merchants data={data} view={view} onOpenMerchant={openMerchant} />
      ) : (
        <CategoryDonut data={data} view={view} viewKey={viewKey} reports={reports} onOpenCategory={openCategory} />
      )}
      {shown && (
        <DrillDrawer data={data} drill={shown} onClose={() => setDrill(null)} onChanged={view.reload} />
      )}
    </>
  )
}

// A category's icon uses its shared catalog entry, falling back to the color
// the server returned for a category missing from the catalog.
const iconCategory = (data: InsightsData, id: number | null, fallback?: string | null) => {
  if (id == null) return null
  const entry = data.categories.get(id)
  if (entry) return entry.color || !fallback ? entry : { ...entry, color: fallback }
  return { id, icon: null, color: fallback ?? null }
}

const colorOf = (data: InsightsData, id: number | null, fallback?: string | null) =>
  categoryDisplayColor(id == null ? null : { id, color: data.categories.get(id)?.color ?? fallback }, fallback)

// behind links the transactions a figure sums (#571). A household opens its
// drawer instead. A parent reaches its whole group, a child or direct row
// stays exact.
const behind = ({ data, view }: Pick<Rows, 'data' | 'view'>, target: SpendTarget) =>
  data.scope === 'personal'
    ? spendingHref({ start: view.period.from, end: view.period.to, categoryID: target.categoryID, subcategoryIDs: target.subcategoryIDs, currency: data.net_worth_currency })
    : undefined

function CategoryDonut({ data, view, viewKey, reports, onOpenCategory }: Rows & {
  reports: string
  onOpenCategory: (target: SpendTarget, name: string, amount: string) => void
}) {
  const rows = view.report!.categories!
  const groups = groupSpendByCategory(data.categories, rows)
  // The ring keeps six parts: the five largest parent groups, and the rest
  // together. Expanding a group adds rows to its list, never new ring parts.
  const own = groups.length > 6 ? groups.slice(0, 5) : groups
  const rest = groups.slice(own.length)
  const slices: Slice[] = [
    ...own.map((group) => ({
      key: group.key,
      name: group.name,
      amount: group.amount,
      color: colorOf(data, group.categoryID, group.direct?.color ?? group.color),
      note: num(group.amount) < 0 ? <Refund /> : undefined,
      to: behind({ data, view }, group.target),
    })),
    ...(rest.length ? [{
      key: 'rest',
      name: `${rest.length} others`,
      amount: rest.reduce((sum, group) => addDecimal(sum, group.amount), '0'),
      to: reports,
    }] : []),
  ]
  return (
    <Donut
      totalLabel="Total spent"
      total={totalOf(view) ?? '0'}
      currency={data.net_worth_currency}
      slices={slices}
      renderList={(state) => <CategorySlices {...state} data={data} view={view} viewKey={viewKey} groups={own} onOpenCategory={onOpenCategory} />}
    />
  )
}

// CategorySlices lists the ring's parts, with a disclosure beside each parent
// that has visible children. Children appear indented in the list only; the
// ring keeps the parent's share.
function CategorySlices({ parts, sum, on, pick, data, view, viewKey, groups, onOpenCategory }: {
  parts: Part[]
  sum: number
  on?: Part
  pick: SlicePick
  data: InsightsData
  view: PeriodView
  viewKey: string
  groups: SpendCategoryGroup[]
  onOpenCategory: (target: SpendTarget, name: string, amount: string) => void
}) {
  const { expanded, toggle } = useExpandedCategories(viewKey)
  const byKey = new Map(groups.map((group) => [group.key, group]))
  const sharedDrill = data.scope === 'household'
  const linked = parts.some((part) => part.to || part.onOpen) || sharedDrill
  return (
    <ul className="min-w-0">
      {parts.map((part) => {
        const group = byKey.get(part.key)
        const open = group?.hasChildren === true && expanded.has(group.key)
        const children = group && open ? spendComponents(data, group) : []
        return (
          <Fragment key={part.key}>
            <li className="flex items-center gap-0.5">
              {group?.hasChildren
                ? <CategoryExpandButton expanded={open} name={group.name} onToggle={() => toggle(group.key)} />
                : <CategoryExpandSpacer />}
              <button
                type="button"
                aria-pressed={pick.pinned === part.key}
                onClick={() => pick.toggle(part.key)}
                onMouseEnter={() => pick.hover(part.key)}
                onMouseLeave={() => pick.hover(null)}
                className={`flex min-h-9 min-w-0 flex-1 items-center gap-2.5 rounded-lg px-2 py-1 text-left text-[0.8125rem] pointer-coarse:min-h-11 ${on === part ? 'bg-tint' : ''}`}
              >
                <span className="dot" style={{ background: part.color }} />
                <span className="min-w-0 flex-1 truncate text-body">{part.name}</span>
                <span className="text-right font-medium text-ink">
                  <AmountDisplay amount={part.amount} currency={data.net_worth_currency} />
                  {part.note}
                </span>
                <span className="w-9 text-right text-xs text-sub md:@max-md:hidden">{share(part.value, sum)}</span>
              </button>
              {part.to
                ? <RowLink to={part.to} label={group ? `${part.name} transactions` : part.name} />
                : part.onOpen
                  ? <RowLink onOpen={part.onOpen} label={part.name} />
                  : sharedDrill && group
                    ? <RowLink onOpen={() => onOpenCategory(group.target, group.name, group.amount)} label={`${part.name} transactions`} />
                    : linked && <span className="-mr-1.5 w-8.5 shrink-0" />}
            </li>
            {children.map((item) => (
              <li key={item.key} className="flex min-h-9 items-center gap-0.5 pl-6 text-[0.8125rem]">
                <CategoryExpandSpacer />
                <span className="flex min-h-9 min-w-0 flex-1 items-center gap-2.5 py-1 pl-2 pointer-coarse:min-h-11">
                  <span className="dot" style={{ background: item.color }} />
                  <span className="min-w-0 flex-1 truncate text-body">{item.name}</span>
                  <span className="text-right font-medium text-ink">
                    <AmountDisplay amount={item.amount} currency={data.net_worth_currency} />
                    {num(item.amount) < 0 && <Refund />}
                  </span>
                  <span className="w-9 text-right text-xs text-sub md:@max-md:hidden">
                    {num(item.amount) < 0 ? '' : share(num(item.amount), sum)}
                  </span>
                </span>
                {behind({ data, view }, item.target) ? (
                  <RowLink to={behind({ data, view }, item.target)!} label={`${item.name} transactions`} />
                ) : sharedDrill ? (
                  <RowLink onOpen={() => onOpenCategory(item.target, item.name, item.amount)} label={`${item.name} transactions`} />
                ) : linked && <span className="-mr-1.5 w-8.5 shrink-0" />}
              </li>
            ))}
          </Fragment>
        )
      })}
    </ul>
  )
}

const Refund = () => <span className="block text-xs font-normal text-sub">net refund</span>

type SpendComponent = {
  key: string
  name: string
  amount: string
  target: SpendTarget
  color?: string
  icon: ReturnType<typeof iconCategory>
}

// spendComponents are the visible parts inside one expanded parent: its
// child categories and its own direct postings, largest amount first.
function spendComponents(data: InsightsData, group: SpendCategoryGroup): SpendComponent[] {
  const list: SpendComponent[] = [
    ...group.children.map((row) => ({
      key: `${group.key}:child:${row.category_id ?? 'none'}`,
      name: row.name,
      amount: row.amount,
      target: { categoryID: row.category_id },
      color: colorOf(data, row.category_id, row.color),
      icon: iconCategory(data, row.category_id, row.color),
    })),
    ...(group.direct ? [{
      key: `${group.key}:direct`,
      name: `Directly in ${group.name}`,
      amount: group.direct.amount,
      target: { categoryID: group.categoryID },
      color: colorOf(data, group.categoryID, group.direct.color ?? group.color),
      icon: iconCategory(data, group.categoryID, group.direct.color ?? group.color),
    }] : []),
  ]
  return list.sort((a, b) => num(b.amount) - num(a.amount) || a.name.localeCompare(b.name))
}

function Merchants({ data, view, onOpenMerchant }: Pick<Rows, 'data' | 'view'> & {
  onOpenMerchant: (merchant: string, amount: string) => void
}) {
  const rows = view.report!.merchants!.slice(0, 5)
  const most = num(rows[0]?.amount ?? '0')
  return (
    <>
      <ul aria-label="Top merchants" className="mt-3">
        {rows.map((m) => (
          <BarRow
            key={m.merchant}
            name={m.merchant}
            beside={`×${m.count}`}
            to={merchantHref(data, view, m.merchant)}
            onOpen={data.scope === 'household' ? () => onOpenMerchant(m.merchant, m.amount) : undefined}
            fill={num(m.amount) / (most || 1)}
            side={<AmountDisplay amount={m.amount} currency={data.net_worth_currency} className="font-medium text-ink" />}
          />
        ))}
      </ul>
    </>
  )
}

// BarRow is one part of the spending.
function BarRow({ lead, icon, name, beside, to, onOpen, fill, side, color, indent }: {
  lead?: ReactNode
  icon?: ReactNode
  name: string
  beside?: string
  to?: string
  onOpen?: () => void
  fill: number
  side: ReactNode
  color?: string
  indent?: boolean
}) {
  return (
    <li className={`flex items-center gap-2.5 py-2 text-[0.8125rem] ${indent ? 'pl-12' : ''}`}>
      {lead}
      {icon}
      <div className="min-w-0 flex-1">
        <div className="flex items-baseline justify-between gap-3">
          <span className="min-w-0 flex-1 break-words text-body">
            {name}
            {beside && <span className="ml-1.5 text-xs text-sub">{beside}</span>}
          </span>
          <span className="shrink-0 text-right text-sub">{side}</span>
        </div>
        <div className="meter mt-1.5"><span style={{ width: `${Math.min(1, Math.max(fill, 0)) * 100}%`, ...(color ? { background: color } : {}) }} /></div>
      </div>
      {to ? <RowLink to={to} label={`${name} transactions`} />
        : onOpen ? <RowLink onOpen={onOpen} label={`${name} transactions`} /> : null}
    </li>
  )
}

const merchantHref = (data: InsightsData, view: PeriodView, merchant: string) =>
  data.scope === 'personal' ? spendingHref({ start: view.period.from, end: view.period.to, merchant, currency: data.net_worth_currency }) : undefined

const BRIEF = 5

// Changes lists what each top-level category did against the days before,
// largest move first. Each period is aggregated by parent before comparing.
function Changes({ data, view, viewKey, every, onEvery, onOpenCategory }: Rows & Pick<Props, 'every' | 'onEvery'> & {
  onOpenCategory: (target: SpendTarget, name: string, amount: string, days: { from: string; to: string }) => void
}) {
  const { expanded, toggle } = useExpandedCategories(viewKey)
  const { previous } = view.period
  const before = comparable(view, data)
  if (!previous) return <p className="empty">All time has no earlier days to compare with.</p>
  if (data.flows_from == null || data.flows_from > previous.from) return <p className="empty">No history to compare with for {previous.label}.</p>
  if (before === undefined) return <p className="empty" role="status">Loading…</p>
  if (before === null) return <PeriodFailed view={view} what="the comparison" />
  const all = view.report?.categories
    ? groupCategoryChanges(data.categories ?? new Map(), view.report.categories, before.categories)
    : []
  if (all.length === 0) return <p className="empty">No spending in either period.</p>
  const visible = every ? all : all.slice(0, BRIEF)
  const hrefFor = (target: SpendTarget) =>
    categoryPeriodHref(data, view.period, view.report?.categories, target)
    ?? categoryPeriodHref(data, previous, before.categories, target)
  const hasTarget = (rows: PeriodReport['categories'] | undefined, target: SpendTarget) =>
    rows?.some(({ category_id: id }) => id === target.categoryID || (id != null && target.subcategoryIDs?.includes(id)))
  const openFor = (target: SpendTarget, name: string, amount: string, earlier: string) => {
    if (data.scope !== 'household') return undefined
    if (hasTarget(view.report?.categories, target)) return () => onOpenCategory(target, name, amount, view.period)
    if (hasTarget(before.categories, target)) return () => onOpenCategory(target, name, earlier, previous)
    return undefined
  }
  return (
    <>
      <ul aria-label={`Change from ${previous.label}`} className="mt-2 divide-y divide-line">
        {visible.map((group) => {
          const open = group.hasChildren && expanded.has(group.key)
          const children = open ? changeComponents(data, group) : []
          return (
            <Fragment key={group.key}>
              <ChangeRow
                data={data}
                name={group.name}
                amount={group.amount}
                before={group.before}
                change={group.change}
                icon={iconCategory(data, group.categoryID, group.direct?.color ?? group.color)}
                expand={group.hasChildren ? { expanded: open, onToggle: () => toggle(group.key) } : undefined}
                to={hrefFor(group.target)}
                onOpen={openFor(group.target, group.name, group.amount, group.before)}
              />
              {children.map((item) => (
                <ChangeRow
                  key={item.key}
                  data={data}
                  indent
                  name={item.name}
                  amount={item.amount}
                  before={item.before}
                  change={item.change}
                  icon={item.icon}
                  to={hrefFor(item.target)}
                  onOpen={openFor(item.target, item.name, item.amount, item.before)}
                />
              ))}
            </Fragment>
          )
        })}
      </ul>
      <div className="mt-3 flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
        <p className="text-xs text-sub">Compared with {previous.label}.</p>
        {all.length > BRIEF && (
          <button type="button" aria-expanded={every} onClick={() => onEvery(!every)} className="btn btn-sm btn-ghost">
            {every ? 'Show fewer' : `Show all ${all.length}`}
          </button>
        )}
      </div>
    </>
  )
}

type ChangeComponent = {
  key: string
  name: string
  amount: string
  before: string
  change: string | null
  target: SpendTarget
  icon: ReturnType<typeof iconCategory>
}

function changeComponents(data: InsightsData, group: CategoryChangeGroup): ChangeComponent[] {
  const list: ChangeComponent[] = [
    ...group.children.map((row) => ({
      key: `${group.key}:child:${row.category_id ?? 'none'}`,
      name: row.name,
      amount: row.amount,
      before: row.before,
      change: row.change,
      target: { categoryID: row.category_id },
      icon: iconCategory(data, row.category_id, row.color),
    })),
    ...(group.direct ? [{
      key: `${group.key}:direct`,
      name: `Directly in ${group.name}`,
      amount: group.direct.amount,
      before: group.direct.before,
      change: group.direct.change,
      target: { categoryID: group.categoryID },
      icon: iconCategory(data, group.categoryID, group.direct.color ?? group.color),
    }] : []),
  ]
  return list.sort((a, b) =>
    Math.abs(num(b.change ?? '0')) - Math.abs(num(a.change ?? '0'))
    || num(b.amount) - num(a.amount)
    || a.name.localeCompare(b.name))
}

function ChangeRow({ data, name, amount, before, change, icon, to, onOpen, expand, indent }: {
  data: InsightsData
  name: string
  amount: string
  before: string
  change: string | null
  icon: ReturnType<typeof iconCategory>
  to?: string
  onOpen?: () => void
  expand?: { expanded: boolean; onToggle: () => void }
  indent?: boolean
}) {
  return (
    <li className={`flex min-h-11 items-center gap-2 py-2 text-[0.8125rem] ${indent ? 'pl-6' : ''}`}>
      {expand
        ? <CategoryExpandButton expanded={expand.expanded} name={name} onToggle={expand.onToggle} />
        : <CategoryExpandSpacer />}
      <CategoryIcon category={icon} size={24} />
      <span className="min-w-0 flex-1 truncate text-body">{name}</span>
      <span className="shrink-0 text-right">
        <AmountDisplay amount={amount} currency={data.net_worth_currency} className="block font-medium text-ink" />
        {change != null && <span className="text-xs text-sub"><AmountDisplay amount={change} currency={data.net_worth_currency} showPlus /> <Percent change={change} before={before} /></span>}
      </span>
      {to ? <RowLink to={to} label={`${name} transactions`} />
        : onOpen ? <RowLink onOpen={onOpen} label={`${name} transactions`} /> : null}
    </li>
  )
}

function Percent({ change, before }: { change: string; before: string }) {
  const [moved, base] = [num(change), num(before)]
  if (base === 0) return moved > 0 ? <>new</> : null
  if (base < 0 || Math.round((moved / base) * 100) === 0) return null
  return <span className={moved > 0 ? 'text-loss' : 'text-gain'}>{moved > 0 ? '▲' : '▼'} {Math.abs((moved / base) * 100).toFixed(0)}%</span>
}
