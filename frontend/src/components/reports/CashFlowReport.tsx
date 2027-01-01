import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { ChartColumnIncreasing, ChevronDown, ChevronRight, Info, X } from 'lucide-react'
import { AmountDisplay } from '../AmountDisplay'
import { PrincipalPaid } from '../PrincipalPaid'
import { CategoryExpandButton, CategoryExpandSpacer } from '../CategoryExpandButton'
import { ModalShell } from '../ModalShell'
import { useExpandedCategories } from '../../hooks/useCategoryGroups'
import { moneyText, num } from '../../lib/money'
import {
  groupByLabel, intersectCategoryIDs, TAB_CHARTS, type ReportChart, type ReportDetailQuery, type ReportTab, type ReportViewFilters,
} from '../../lib/reports'
import {
  cashFlowSankey,
  cashFlowSideGroups,
  cashFlowStats,
  cashFlowTrend,
  reportPartial,
  type CashFlowSelection,
  type SankeyNode,
} from '../../lib/reportsCashFlow'
import type { CategoryCatalog } from '../../lib/categoryTree'
import type { ReportOptions, ReportSummary } from '../../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../../types/scope'
import { CashFlowSankeyChart, CashFlowTrendChart } from './CashFlowCharts'
import { ReportTransactions } from './ReportTransactions'

// CashFlowReport is the Cash Flow tab of Reports: totals, Savings rate when
// the book allows it, the Sankey and Trend charts with selection, and the
// Income/Spending side lists. Personal selections open the matching
// transactions; Household also drills into shared rows, read-only.
export function CashFlowReport({ scope, report, options, catalog, viewKey, chart, onChartChange, onExploreTab, hasFilters, onClearFilters, filter, version, onChanged, onFilterTag }: {
  scope: Scope
  report: ReportSummary
  options: ReportOptions | null
  catalog: CategoryCatalog
  viewKey: string
  chart: ReportChart
  onChartChange: (chart: ReportChart) => void
  onExploreTab: (tab: ReportTab) => void
  hasFilters: boolean
  onClearFilters: () => void
  filter: ReportViewFilters
  version: number
  onChanged: () => void
  onFilterTag: (tag: string) => void
}) {
  const personal = scope !== SCOPE_HOUSEHOLD
  const currency = report.currency
  const partial = reportPartial(report)
  const stats = cashFlowStats(report, personal, hasFilters)
  const { expanded, toggle } = useExpandedCategories(viewKey)
  const sankey = cashFlowSankey(report, options, catalog, expanded)
  const trend = cashFlowTrend(report)
  const incomeRows = cashFlowSideGroups(report, 'income', options, catalog, expanded)
  const spendingRows = cashFlowSideGroups(report, 'spending', options, catalog, expanded)
  const [selectedKey, setSelectedKey] = useState<string | null>(null)
  const [detailKey, setDetailKey] = useState<string | null>(null)
  const [listOpen, setListOpen] = useState(false)
  const [methodOpen, setMethodOpen] = useState(false)
  const [principalOpen, setPrincipalOpen] = useState(false)
  const [focusCollapseRequest, setFocusCollapseRequest] = useState(0)
  const [chartFocus, setChartFocus] = useState<string | null>(null)
  const collapseRef = useRef<HTMLButtonElement | null>(null)
  const clearChartFocus = useCallback(() => setChartFocus(null), [])
  useEffect(() => {
    if (focusCollapseRequest === 0) return
    collapseRef.current?.focus()
  }, [focusCollapseRequest])

  const whole: CashFlowSelection = {
    key: 'whole',
    name: personal ? 'Net' : 'Shared net',
    amount: report.net,
    showPlus: true,
    kind: 'whole',
    count: report.count,
    partial,
    direction: 'net',
    from: report.from,
    to: report.to,
  }
  const choices = new Map<string, CashFlowSelection>()
  choices.set(whole.key, whole)
  for (const node of [...sankey.left, ...sankey.right]) choices.set(node.key, node.selection)
  for (const bucket of trend.buckets) {
    // Only periods and parts the Trend chart can select are valid choices:
    // an empty month is a plain label and a zero part is not drawn.
    if (bucket.hasData) choices.set(bucket.selection.key, bucket.selection)
    for (const part of bucket.parts) {
      if (part.plot !== 0) choices.set(part.key, part.selection)
    }
  }
  for (const row of [...incomeRows, ...spendingRows]) choices.set(row.key, row.selection)
  const selected = selectedKey ? choices.get(selectedKey) ?? null : null
  const detailSelection = detailKey ? choices.get(detailKey) ?? null : null
  // After an edit the selected node or period can leave the report. Adjust
  // the stored keys during render so a stale choice never comes back.
  if (selectedKey != null && !choices.has(selectedKey)) setSelectedKey(null)
  if (detailKey != null && !choices.has(detailKey)) setDetailKey(null)
  const shown = selected ?? whole
  const detailQuery: ReportDetailQuery | null = detailSelection ? {
    from: detailSelection.from ?? report.from,
    to: detailSelection.to ?? report.to,
    direction: detailSelection.direction ?? 'net',
    groupBy: report.group_by,
    groupKey: detailSelection.groupKey,
    filter,
    categoryIDs: detailSelection.categoryIDs ? intersectCategoryIDs(filter, detailSelection.categoryIDs) : undefined,
  } : null

  // Closing a group moves a selected child/direct row to the parent group in
  // the same direction; validation below clears it when no parent choice exists.
  const toggleGroup = (groupKey: string) => {
    if (expanded.has(groupKey)) {
      const retarget = (key: string | null): string | null => {
        const choice = key ? choices.get(key) : undefined
        if (!choice || choice.parentKey !== groupKey) return key
        return `${choice.direction ?? 'spending'}:${groupKey}`
      }
      setSelectedKey((key) => retarget(key))
      setDetailKey((key) => retarget(key))
    }
    toggle(groupKey)
  }
  // Activating a collapsed parent in the chart selects that direction's parent
  // and opens the group in one step; components simply select themselves.
  const selectSankeyNode = (node: SankeyNode) => {
    if (node.expandable && node.categoryGroupKey && !expanded.has(node.categoryGroupKey)) {
      const direction = node.selection.direction === 'income' ? 'income' : 'spending'
      setSelectedKey(`${direction}:${node.categoryGroupKey}`)
      toggle(node.categoryGroupKey)
      setFocusCollapseRequest((request) => request + 1)
      return
    }
    setSelectedKey(node.key)
  }
  // Only the Sankey adds Collapse to the selection bar, while the selected
  // parent or one of its components belongs to an expanded group. Trend and
  // other charts keep their existing list-only collapse. Clearing selection
  // stays separate.
  const collapseTarget = (() => {
    if (chart !== 'sankey' || !selected) return null
    const direction = selected.direction
    if (direction !== 'income' && direction !== 'spending') return null
    const groupKey = selected.parentKey
      ?? (selected.key.startsWith(`${direction}:`) ? selected.key.slice(direction.length + 1) : null)
    if (!groupKey || !expanded.has(groupKey)) return null
    const parentRow = [...incomeRows, ...spendingRows].find((row) => row.key === `${direction}:${groupKey}` && row.expandable)
    if (!parentRow) return null
    return { key: groupKey, direction, name: parentRow.name }
  })()
  const collapseSelectedGroup = () => {
    if (!collapseTarget) return
    toggleGroup(collapseTarget.key)
    setChartFocus(`${collapseTarget.direction}:${collapseTarget.key}`)
  }
  const periodBuckets = trend.buckets.filter((bucket) => bucket.hasData)
  const unfiled = report.groups.find((group) => group.key === 'category:none')
  const unfiledIncome = unfiled && num(unfiled.income) > 0 ? unfiled.income : null
  const netClass = num(report.net) < 0 ? 'text-loss' : num(report.net) > 0 ? 'text-gain' : ''
  const showSavings = stats.savingsRate != null
  const subtitle = selectionSubtitle(shown, personal)

  return (
    <div className={selected ? 'max-md:pb-24' : ''}>
      {personal && hasFilters && (
        <p className="note mt-3">
          Filtered cash flow · Savings rate needs the full book.{' '}
          <button type="button" className="link text-xs" onClick={onClearFilters}>Clear filters</button>
        </p>
      )}
      {personal && unfiledIncome && (
        <p className="note mt-3">
          Income includes <AmountDisplay amount={unfiledIncome} currency={currency} /> in uncategorized deposits. A transfer could overstate your savings.
        </p>
      )}

      <div
        onKeyDown={(event) => {
          if (event.key === 'Escape' && selected) {
            event.stopPropagation()
            setSelectedKey(null)
          }
        }}
      >
      <section aria-label="Cash flow report" className="card mt-4">
        <dl
          aria-label="Report totals"
          className={`grid divide-x divide-line border-b border-line px-4 py-4 md:px-6 md:py-5 ${
            showSavings ? 'grid-cols-2 md:grid-cols-4' : 'grid-cols-3'
          }`}
        >
          <Stat label={stats.incomeLabel} color="var(--color-income)">
            <AmountDisplay amount={stats.income} currency={currency} />
          </Stat>
          <Stat label={stats.spendingLabel} color="var(--color-chart)">
            <AmountDisplay amount={stats.spending} currency={currency} />
            <PrincipalPaid
              amount={report.principal_paid}
              complete={report.principal_paid_complete ?? true}
              currency={currency}
              onOpen={personal ? () => setPrincipalOpen(true) : undefined}
              className="mt-1 font-normal"
            />
          </Stat>
          <Stat label={stats.netLabel} className={netClass}>
            <AmountDisplay amount={stats.net} currency={currency} showPlus />
          </Stat>
          {showSavings && (
            <Stat label="Savings rate" className={netClass}>{stats.savingsRate}</Stat>
          )}
        </dl>

        <div className="flex flex-wrap items-center justify-between gap-2 px-4 pt-4 md:px-6 md:pt-5">
          <div role="group" aria-label="Cash flow chart" className="inline-flex items-center gap-0.5 rounded-xl bg-muted p-1">
            {TAB_CHARTS['cash-flow'].map((option) => {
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
          {personal && chart === 'trend' ? (
            <span className="text-xs text-sub">Income vs. spending</span>
          ) : null}
        </div>

        <div className="px-4 pb-3 pt-2 md:px-6 md:pb-4">
          {chart === 'trend' ? (
            <>
              <CashFlowTrendChart
                trend={trend}
                every={report.every}
                selectedKey={selected?.key ?? null}
                onSelect={(choice) => setSelectedKey(choice.key)}
                currency={currency}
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
          ) : (
            <CashFlowSankeyChart
              sankey={sankey}
              selectedKey={selected?.key ?? null}
              onSelect={selectSankeyNode}
              currency={currency}
              focusKey={chartFocus}
              onFocusHandled={clearChartFocus}
            />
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
                <b className="font-semibold text-ink">{shown.name}</b> · <AmountDisplay amount={shown.amount} currency={currency} showPlus={shown.showPlus} />
              </div>
              <div className="mt-0.5 text-xs text-sub">{subtitle}</div>
            </div>
            {collapseTarget && (
              <button
                ref={collapseRef}
                type="button"
                onClick={collapseSelectedGroup}
                title={`Collapse ${collapseTarget.name}`}
                className="link inline-flex min-h-10 shrink-0 items-center px-1.5 text-xs font-medium"
              >
                Collapse
              </button>
            )}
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

      <div className="mt-4 grid gap-4 md:grid-cols-2">
        {(['income', 'spending'] as const).map((side) => {
          const title = side === 'income' ? 'Income' : 'Spending'
          const rows = side === 'income' ? incomeRows : spendingRows
          const max = Math.max(1, ...rows.map((row) => Math.abs(row.value)))
          return (
            <section key={side} aria-label={`${title} by ${groupByLabel(report.group_by).toLowerCase()}`} className="card card-pad">
              <div className="flex items-center justify-between gap-2">
                <h2 className="card-title">{title}</h2>
                <button type="button" className="link inline-flex items-center gap-1 text-xs" onClick={() => onExploreTab(side)}>
                  Explore <ChevronRight size={14} aria-hidden="true" />
                </button>
              </div>
              {rows.length === 0 ? (
                <p className="mt-3 text-sm text-sub">No matching amounts.</p>
              ) : (
                <ul className="mt-2">
                  {rows.map((row) => {
                    const active = selected?.key === row.selection.key
                    const grouped = report.group_by === 'category'
                    return (
                      <li key={row.key} className={`border-t border-line first:border-t-0 ${row.depth === 1 ? 'pl-4' : ''}`}>
                        <div className="flex min-w-0 items-center gap-0.5">
                          {row.expandable
                            ? <CategoryExpandButton expanded={row.expanded === true} name={row.name} onToggle={() => toggleGroup(row.groupKey)} />
                            : row.depth === 1 || grouped ? <CategoryExpandSpacer /> : null}
                          <button
                            type="button"
                            aria-pressed={active}
                            aria-label={`${row.name} ${moneyText(row.amount, currency)} in ${title.toLowerCase()}`}
                            onClick={() => setSelectedKey(row.selection.key)}
                            className={`flex min-h-11 min-w-0 flex-1 items-center gap-2.5 rounded-lg px-1.5 py-1.5 text-left text-[0.8125rem] ${
                              active ? 'bg-tint' : ''
                            }`}
                          >
                            <span className="dot shrink-0" style={{ background: row.negative ? 'var(--color-loss)' : row.color }} aria-hidden="true" />
                            <span className="min-w-0 flex-1 break-words text-body">{row.name}</span>
                            <span className="hidden h-2 w-[23%] shrink-0 overflow-hidden rounded-full bg-muted sm:block" aria-hidden="true">
                              <span
                                className="block h-full rounded-full"
                                style={{ background: row.negative ? 'var(--color-loss)' : row.color, width: `${100 * Math.min(1, Math.abs(row.value) / max)}%` }}
                              />
                            </span>
                            <AmountDisplay amount={row.amount} currency={currency} className="min-w-16 text-right font-medium text-ink" />
                          </button>
                        </div>
                      </li>
                    )
                  })}
                </ul>
              )}
            </section>
          )
        })}
      </div>
      </div>

      {listOpen && (
        <ModalShell look="dialog" title="Choose a period" sub="Only periods with amounts · Cash Flow" onClose={() => setListOpen(false)} dismissable>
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
                  <AmountDisplay amount={bucket.net} currency={currency} showPlus />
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
            <p><b className="font-semibold text-ink">Net</b> is income minus spending. A shortfall is the gap, not additional income. Net left is not a deposit.</p>
            <p><b className="font-semibold text-ink">Savings rate</b> is net divided by positive income. Only available for unfiltered, complete Personal totals.</p>
            <p><b className="font-semibold text-ink">{currency}</b> uses the book’s exchange rate as of each transaction date. Missing rates are flagged.</p>
            <p>{personal ? 'Hidden accounts and transactions are excluded.' : 'Every account shared with the household counts.'}</p>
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
      {personal && principalOpen && report.principal_paid != null && (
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

function Stat({ label, color, className = '', children }: { label: string; color?: string; className?: string; children: ReactNode }) {
  return (
    <div className="min-w-0 px-2 first:pl-0 md:px-5">
      <dt className="flex items-center gap-1.5 text-[11px] text-sub md:text-xs">
        {color && <span className="dot shrink-0" style={{ background: color }} aria-hidden="true" />}
        {label}
      </dt>
      <dd className={`mt-0.5 text-lg font-semibold tracking-[-0.035em] text-ink md:text-2xl ${className}`}>{children}</dd>
    </div>
  )
}

function selectionSubtitle(selection: CashFlowSelection, personal: boolean): string {
  if (!personal) return 'Shared accounts only · Summary'
  const parts: string[] = []
  if (selection.partial) parts.push('Partial')
  if (selection.count != null) parts.push(`${selection.count} ${selection.count === 1 ? 'transaction' : 'transactions'}`)
  if (selection.kind === 'whole' && !selection.partial) parts.push('Tap to inspect')
  if (selection.kind === 'part' && selection.series) parts.push(`${selection.series === 'income' ? 'Income' : 'Spending'} for this period`)
  if (selection.kind === 'bucket') parts.push('Net for this period')
  return parts.join(' · ') || (selection.kind === 'whole' ? 'Tap to inspect' : 'Summary')
}
