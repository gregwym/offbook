import { useState, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { ChartColumnIncreasing, ChevronDown, ChevronRight, Info, X } from 'lucide-react'
import { AmountDisplay } from '../AmountDisplay'
import { PrincipalPaid } from '../PrincipalPaid'
import { ModalShell } from '../ModalShell'
import { useExpandedCategories } from '../../hooks/useCategoryGroups'
import { useMinWidth } from '../../hooks/useMinWidth'
import { moneyText } from '../../lib/money'
import { groupByLabel, intersectCategoryIDs, TAB_CHARTS, type ReportBarLayout, type ReportChart, type ReportDetailQuery, type ReportViewFilters } from '../../lib/reports'
import {
  areaFallback,
  breakdownGroups,
  breakdownTrend,
  donutModel,
  treemapLayout,
  type BreakdownSelection,
  type BreakdownSide,
} from '../../lib/reportsBreakdown'
import type { CategoryCatalog } from '../../lib/categoryTree'
import type { ReportOptions, ReportSummary } from '../../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../../types/scope'
import { BreakdownDonut, BreakdownRankList, BreakdownTreemap, BreakdownTrendChart } from './BreakdownCharts'
import { ReportTransactions } from './ReportTransactions'

const titleFor = (side: BreakdownSide): string => side === 'income' ? 'Income' : 'Spending'

// SpendingIncomeReport is the shared Spending and Income card. The same
// Donut, Rank, Trend and Treemap charts read the current summary, keep one
// selection between chart and ranking, and fall back to a signed Rank when
// a missing rate or non-positive total makes area or shares misleading.
export function SpendingIncomeReport({ scope, report, tab, options, catalog, viewKey, chart, onChartChange, layout, onLayoutChange, filter, version, onChanged, onFilterTag }: {
  scope: Scope
  report: ReportSummary
  tab: BreakdownSide
  options: ReportOptions | null
  catalog: CategoryCatalog
  viewKey: string
  chart: ReportChart
  onChartChange: (chart: ReportChart) => void
  layout: ReportBarLayout
  onLayoutChange: (layout: ReportBarLayout) => void
  filter: ReportViewFilters
  version: number
  onChanged: () => void
  onFilterTag: (tag: string) => void
}) {
  const personal = scope !== SCOPE_HOUSEHOLD
  const side = tab
  const title = titleFor(side)
  const currency = report.currency
  const { expanded, toggle } = useExpandedCategories(viewKey)
  const groups = breakdownGroups(report, side, options, catalog, expanded)
  const fallback = areaFallback(report, side, chart)
  const plotChart: ReportChart = fallback ? 'rank' : chart
  const wide = useMinWidth(736)
  const narrow = !useMinWidth(590)
  const trend = chart === 'trend' ? breakdownTrend(report, side, options, layout, wide, catalog, expanded) : null
  const donut = plotChart === 'donut' ? donutModel(groups, title) : null
  const tiles = plotChart === 'treemap' ? treemapLayout(groups.listRows, narrow) : []
  const periodBuckets = trend ? trend.buckets.filter((bucket) => bucket.hasData) : []

  const [selectedKey, setSelectedKey] = useState<string | null>(null)
  const [detailKey, setDetailKey] = useState<string | null>(null)
  const [listOpen, setListOpen] = useState(false)
  const [methodOpen, setMethodOpen] = useState(false)
  const [principalOpen, setPrincipalOpen] = useState(false)

  const choices = new Map<string, BreakdownSelection>()
  choices.set(groups.whole.key, groups.whole)
  for (const row of groups.listRows) choices.set(row.selection.key, row.selection)
  for (const row of groups.rows) choices.set(row.selection.key, row.selection)
  if (trend) {
    for (const row of trend.groups) choices.set(row.selection.key, row.selection)
    for (const row of trend.listRows) choices.set(row.selection.key, row.selection)
    for (const bucket of trend.buckets) {
      // Match the chart: empty periods are labels and zero parts are not drawn.
      if (bucket.hasData) choices.set(bucket.selection.key, bucket.selection)
      for (const part of bucket.parts) {
        if (part.plot !== 0) choices.set(part.key, part.selection)
      }
    }
  }
  const selected = selectedKey ? choices.get(selectedKey) ?? null : null
  const detailSelection = detailKey ? choices.get(detailKey) ?? null : null
  // After an edit the selected group or trend part can leave the report.
  // Adjust the stored keys during render so a stale choice never comes back.
  if (selectedKey != null && !choices.has(selectedKey)) setSelectedKey(null)
  if (detailKey != null && !choices.has(detailKey)) setDetailKey(null)
  const shown = selected ?? groups.whole
  const detailQuery: ReportDetailQuery | null = detailSelection ? {
    from: detailSelection.from ?? report.from,
    to: detailSelection.to ?? report.to,
    direction: detailSelection.direction ?? side,
    groupBy: report.group_by,
    groupKey: detailSelection.groupKey,
    filter,
    categoryIDs: detailSelection.categoryIDs ? intersectCategoryIDs(filter, detailSelection.categoryIDs) : undefined,
  } : null

  // Collapsing a group that contains the selected child or direct row moves
  // the selection to the parent group (same direction, and same period part
  // for Trend); if that parent has no matching row/part the choice validation
  // below clears it.
  const toggleGroup = (groupKey: string) => {
    if (expanded.has(groupKey)) {
      const retarget = (key: string | null): string | null => {
        const choice = key ? choices.get(key) : undefined
        if (!choice || choice.parentKey !== groupKey) return key
        return choice.kind === 'part' && choice.from != null
          ? `part:${side}:${groupKey}:${choice.from}`
          : `group:${side}:${groupKey}`
      }
      setSelectedKey((key) => retarget(key))
      setDetailKey((key) => retarget(key))
    }
    toggle(groupKey)
  }
  const headerMeta = personal
    ? `${title} · Personal`
    : `${title} · Shared accounts only`
  const refundNotice = !fallback && (plotChart === 'donut' || plotChart === 'treemap') && groups.hasNegative
    ? `Positive groups ${moneyText(groups.positiveTotal, currency)} · ${side === 'income' ? 'Negative groups' : 'Net refunds'} ${moneyText(groups.negativeTotal, currency)}. Shares use positive groups only.`
    : null
  const fallbackText = fallback === 'missing'
    ? 'Shares need all exchange rates. Showing signed amounts instead.'
    : fallback === 'nonpositive'
      ? `${side === 'income' ? 'Corrections' : 'Refunds'} leave zero or negative amounts. Showing signed amounts instead.`
      : null
  const subtitle = breakdownSubtitle(shown, personal, title)

  const clearOnEscape = (event: ReactKeyboardEvent) => {
    if (event.key === 'Escape' && selected) {
      event.stopPropagation()
      setSelectedKey(null)
    }
  }

  return (
    <div className={selected ? 'max-md:pb-24' : ''}>
      {refundNotice && <p role="status" className="note note-warn mt-3">{refundNotice}</p>}

      <div onKeyDown={clearOnEscape}>
      <section
        aria-label={`${title} report`}
        className="card mt-4"
      >
        <div className="flex flex-wrap items-start justify-between gap-3 px-4 pt-4 md:px-6 md:pt-5">
          <div className="min-w-0">
            <div className="text-xs text-sub">{headerMeta}</div>
            <div className="mt-0.5 text-2xl font-semibold tracking-[-0.035em] text-ink md:text-[1.5625rem]">
              <AmountDisplay amount={groups.total} currency={currency} />
            </div>
            {side === 'spending' && (
              <PrincipalPaid
                amount={report.principal_paid}
                complete={report.principal_paid_complete ?? true}
                currency={currency}
                onOpen={() => setPrincipalOpen(true)}
                className="mt-1.5"
              />
            )}
          </div>
          <div role="group" aria-label={`${title} chart`} className="inline-flex items-center gap-0.5 rounded-xl bg-muted p-1">
            {TAB_CHARTS[side].map((option) => {
              const active = chart === option.value
              return (
                <button
                  key={option.value}
                  type="button"
                  aria-pressed={active}
                  onClick={() => {
                    if (active) return
                    setSelectedKey(null)
                    setDetailKey(null)
                    setListOpen(false)
                    onChartChange(option.value)
                  }}
                  className={`inline-flex min-h-8 items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors ${
                    active ? 'bg-surface text-accent shadow-card' : 'text-sub hover:text-ink'
                  }`}
                >
                  {option.value === 'trend' && <ChartColumnIncreasing size={14} aria-hidden="true" />}
                  {option.label}
                </button>
              )
            })}
          </div>
        </div>

        <div className="px-4 pb-3 pt-2 md:px-6 md:pb-4">
          {fallbackText && <p role="status" className="note note-warn mb-3">{fallbackText}</p>}

          {plotChart === 'donut' && donut && (
            <BreakdownDonut
              model={donut}
              rows={groups.listRows}
              side={side}
              currency={currency}
              selectedKey={selected?.key ?? null}
              onSelect={(choice) => setSelectedKey(choice.key)}
              onToggle={report.group_by === 'category' ? toggleGroup : undefined}
              showLead={report.group_by === 'category'}
            />
          )}
          {plotChart === 'rank' && (
            <div className="mt-3">
              <BreakdownRankList
                rows={groups.listRows}
                side={side}
                currency={currency}
                selectedKey={selected?.key ?? null}
                onSelect={(choice) => setSelectedKey(choice.key)}
                onToggle={report.group_by === 'category' ? toggleGroup : undefined}
                showLead={report.group_by === 'category'}
              />
            </div>
          )}
          {plotChart === 'treemap' && (
            <BreakdownTreemap
              tiles={tiles}
              side={side}
              currency={currency}
              selectedKey={selected?.key ?? null}
              onSelect={(choice) => setSelectedKey(choice.key)}
            />
          )}
          {plotChart === 'trend' && trend && (
            <>
              <BreakdownTrendChart
                trend={trend}
                every={report.every}
                currency={currency}
                selectedKey={selected?.key ?? null}
                onSelect={(choice) => setSelectedKey(choice.key)}
                layout={layout}
                onLayoutChange={onLayoutChange}
              />
              {periodBuckets.length > 0 && (
                <button
                  type="button"
                  aria-haspopup="dialog"
                  onClick={() => setListOpen(true)}
                  className="mt-2 flex min-h-10 w-full items-center justify-between gap-2 rounded-lg py-2 text-left text-xs font-medium text-accent"
                >
                  Choose a period from the list <ChevronDown size={15} aria-hidden="true" />
                </button>
              )}
            </>
          )}

          <div
            aria-label="Selection details"
            aria-live="polite"
            className={`mt-2 flex min-h-14 items-center gap-2 rounded-xl bg-muted px-3.5 py-3 ${
              selected
                ? 'max-md:fixed max-md:inset-x-0 max-md:bottom-[calc(4.5rem+env(safe-area-inset-bottom))] max-md:z-30 max-md:rounded-none max-md:bg-tint max-md:px-4 max-md:shadow-float'
                : ''
            }`}
          >
            <div className="min-w-0 flex-1">
              <div className="text-[0.8125rem] md:text-sm">
                <b className="font-semibold text-ink">{shown.name}</b> · <AmountDisplay amount={shown.amount} currency={currency} />
              </div>
              <div className="mt-0.5 text-xs text-sub">{subtitle}</div>
            </div>
            <button
              type="button"
              onClick={() => setDetailKey(shown.key)}
              className="link inline-flex min-h-10 shrink-0 items-center gap-1 px-1.5 text-xs font-medium"
            >
              Transactions <ChevronRight size={14} aria-hidden="true" />
            </button>
            {selected && (
              <button type="button" aria-label="Clear selection" className="icon-btn shrink-0" onClick={() => setSelectedKey(null)}>
                <X size={16} aria-hidden="true" />
              </button>
            )}
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line px-4 py-3 text-xs text-sub md:px-6">
          <span>{currency} · {personal ? 'Transfers & trades excluded' : 'Shared transactions only'}</span>
          <button type="button" className="link inline-flex items-center gap-1 text-xs" onClick={() => setMethodOpen(true)}>
            <Info size={14} aria-hidden="true" /> How it adds up
          </button>
        </div>
      </section>

      {!fallback && (plotChart === 'treemap' || plotChart === 'trend') && (
        <section aria-label={`${title} by ${groupByLabel(report.group_by).toLowerCase()}`} className="card card-pad mt-4">
          <h2 className="card-title">{title} by {groupByLabel(report.group_by).toLowerCase()}</h2>
          <BreakdownRankList
            rows={groups.listRows}
            side={side}
            currency={currency}
            selectedKey={selected?.key ?? null}
            onSelect={(choice) => setSelectedKey(choice.key)}
            onToggle={report.group_by === 'category' ? toggleGroup : undefined}
            showLead={report.group_by === 'category'}
          />
        </section>
      )}
      </div>

      {listOpen && trend && (
        <ModalShell look="dialog" title="Choose a period" sub={`Only periods with amounts · ${title}`} onClose={() => setListOpen(false)} dismissable>
          <ul className="sheet-body divide-y divide-line">
            {periodBuckets.map((bucket) => (
              <li key={bucket.key}>
                <button
                  type="button"
                  className="flex min-h-12 w-full items-center justify-between gap-3 py-3 text-left text-sm"
                  onClick={() => {
                    setSelectedKey(bucket.selection.key)
                    setListOpen(false)
                  }}
                >
                  <span className="min-w-0 flex-1 text-body">{bucket.label}</span>
                  <AmountDisplay amount={bucket.amount} currency={currency} />
                </button>
              </li>
            ))}
          </ul>
        </ModalShell>
      )}

      {methodOpen && (
        <ModalShell look="dialog" title="How it adds up" onClose={() => setMethodOpen(false)} dismissable>
          <div className="sheet-body space-y-3 text-sm text-body">
            <p><b className="font-semibold text-ink">Income</b> includes dividends, less anything taken back in an Income category, such as a payroll correction. Transfers, investment buys and sells, opening balances and adjustments are left out.</p>
            <p><b className="font-semibold text-ink">Spending</b> is purchases less refunds in the selected dates. A split contributes only its matching parts.</p>
            <p><b className="font-semibold text-ink">Net</b> is income minus spending, fixed assets and debt repayment. A shortfall is the gap, not additional income. Net left is not a deposit.</p>
            <p><b className="font-semibold text-ink">Fixed assets</b> is money into things you own: principal you pay on a home or car loan, and payments filed under the Fixed assets category. One payment or split line can point at one added asset; any part without an asset counts as Other fixed assets. <b className="font-semibold text-ink">Debt repayment</b> is principal on loans with no asset behind them, such as student loans. You can switch a loan between the two in its account settings. Neither is spending, and filtering by category, merchant or tag leaves both out.</p>
            <p><b className="font-semibold text-ink">Principal paid</b> is what loan payments took off the balance. It is not part of Spending.</p>
            <p><b className="font-semibold text-ink">Savings rate</b> is income minus spending, divided by positive income. Fixed assets and debt repayment count as saved. Only available for unfiltered, complete Personal totals.</p>
            <p><b className="font-semibold text-ink">{currency}</b> uses the book’s exchange rate as of each transaction date. Missing rates are flagged.</p>
            <p>{personal ? 'Hidden accounts and transactions are excluded.' : 'Every account shared with the household counts. Hidden transactions are excluded.'}</p>
          </div>
        </ModalShell>
      )}

      {detailSelection && detailQuery && (
        <ReportTransactions
          scope={scope}
          report={report}
          query={detailQuery}
          version={version}
          name={detailSelection.name}
          amount={detailSelection.amount}
          onClose={() => setDetailKey(null)}
          onChanged={onChanged}
          onFilterTag={onFilterTag}
        />
      )}
      {principalOpen && report.principal_paid != null && (
        <ReportTransactions
          scope={scope}
          report={report}
          query={{ from: report.from, to: report.to, direction: 'principal', groupBy: report.group_by, filter }}
          version={version}
          name="Principal paid"
          amount={report.principal_paid}
          onClose={() => setPrincipalOpen(false)}
          onChanged={onChanged}
          onFilterTag={onFilterTag}
        />
      )}
    </div>
  )
}

function breakdownSubtitle(selection: BreakdownSelection, personal: boolean, title: string): string {
  if (!personal) return 'Shared accounts only · Summary'
  if (selection.kind === 'whole') return selection.partial ? 'Partial' : 'Tap to inspect'
  if (selection.kind === 'group') return selection.partial ? 'Partial' : 'Summary'
  return selection.partial ? `Partial · ${title} for this period` : `${title} for this period`
}
