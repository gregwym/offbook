import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { PartialBadge } from '../PartialBadge'
import { num } from '../../lib/money'
import type { ReportBarLayout, ReportChart, ReportTab, ReportViewFilters } from '../../lib/reports'
import { breakdownGroups } from '../../lib/reportsBreakdown'
import type { ReportOptions, ReportSummary } from '../../types/reports'
import type { CategoryCatalog } from '../../lib/categoryTree'
import { SCOPE_HOUSEHOLD, type Scope } from '../../types/scope'
import { CashFlowReport } from './CashFlowReport'
import { SpendingIncomeReport } from './SpendingIncomeReport'

const TAB_EMPTY: Record<ReportTab, string> = { 'cash-flow': 'transactions', spending: 'spending', income: 'income' }

// ReportSummaryView shows the figures of one report write: totals, partial
// status, coverage, the distinct empty states, the current tab's chart and
// its personal drill-down.
export function ReportSummaryView({ scope, report, tab, options, catalog, viewKey, chart, hasFilters, onClearFilters, onChartChange, onExploreTab, layout, onLayoutChange, filter, version, onChanged, onFilterTag }: {
  scope: Scope
  report: ReportSummary
  tab: ReportTab
  options: ReportOptions | null
  catalog: CategoryCatalog
  viewKey: string
  chart: ReportChart
  hasFilters: boolean
  onClearFilters: () => void
  onChartChange: (chart: ReportChart) => void
  onExploreTab: (tab: ReportTab) => void
  layout: ReportBarLayout
  onLayoutChange: (layout: ReportBarLayout) => void
  filter: ReportViewFilters
  version: number
  onChanged: () => void
  onFilterTag: (tag: string) => void
}) {
  const personal = scope !== SCOPE_HOUSEHOLD
  const missing = report.missing ?? []
  const relevantMissing = tab === 'cash-flow' ? missing : missing.filter((item) => num(item[tab]) !== 0)
  const partial = !report.complete || missing.length > 0
  const sharedEmpty = scope === SCOPE_HOUSEHOLD && report.history_from == null && report.flows_from == null
  const sharedNoFlows = scope === SCOPE_HOUSEHOLD && !sharedEmpty && report.flows_from == null
  // Empty states follow the current tab: a summary with only the other
  // direction's flows has no rows for this tab and is reported as no match.
  // A range whose spending nets to zero but has loan payments still shows the
  // totals card, because Principal paid sits beside the spending total (#1247).
  const hasPrincipal = tab !== 'income' && report.principal_paid != null
  const noRows = (tab === 'cash-flow'
    ? report.groups.length === 0
    : breakdownGroups(report, tab, options, catalog).rows.length === 0) && !hasPrincipal
  const noPriced = personal && noRows && relevantMissing.length > 0
  const noMatching = noRows && relevantMissing.length === 0 && !sharedEmpty && !sharedNoFlows

  return (
    <>
      {partial && (
        <div role="status" className="note note-warn mt-3">
          <div className="flex flex-wrap items-center gap-2">
            <PartialBadge label="Partial" title="Partial totals. Some transactions had no exchange rate on their date." />
            <span>
              {personal && missing.length > 0
                ? `No exchange rate for ${missing.reduce((count, item) => count + (item.count ?? 1), 0)} transaction${missing.reduce((count, item) => count + (item.count ?? 1), 0) === 1 ? '' : 's'}.`
                : 'Totals leave out transactions without an exchange rate on their date.'}
            </span>
          </div>
          {personal && missing.length > 0 && (
            <ul aria-label="Excluded original amounts" className="mt-2 space-y-1">
              {missing.map((item) => (
                <li key={item.currency} className="flex flex-wrap items-center gap-x-2 text-xs">
                  <span className="font-medium text-body">{item.currency}</span>
                  {num(item.spending) !== 0 && (
                    <span>Spending <AmountDisplay amount={item.spending} currency={item.currency} /></span>
                  )}
                  {num(item.income) !== 0 && (
                    <span>Income <AmountDisplay amount={item.income} currency={item.currency} /></span>
                  )}
                  {item.count != null && <span>· {item.count} {item.count === 1 ? 'transaction' : 'transactions'}</span>}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {sharedEmpty ? (
        <section aria-label="No shared transactions" className="card empty mt-4">
          <h2 className="card-title">No shared transactions</h2>
          <p className="mt-1">Balances alone cannot show cash flow.</p>
          <CoverageNotes report={report} />
        </section>
      ) : sharedNoFlows ? (
        <section aria-label="No shared income or spending" className="card empty mt-4">
          <h2 className="card-title">No shared income or spending</h2>
          <p className="mt-1">Shared transfers and zero rows are not cash flow.</p>
          <CoverageNotes report={report} />
        </section>
      ) : noPriced ? (
        <section aria-label="No priced transactions" className="card empty mt-4">
          <h2 className="card-title">No priced transactions</h2>
          <p className="mt-1">No exchange rate was found for these transactions. Try another date range.</p>
          <CoverageNotes report={report} />
        </section>
      ) : noMatching ? (
        <section aria-label="No matching transactions" className="card empty mt-4">
          <h2 className="card-title">No matching {TAB_EMPTY[tab]}</h2>
          <p className="mt-1">Try another date range{hasFilters ? ' or clear your filters' : ''}.</p>
          <CoverageNotes report={report} />
          {hasFilters && <button type="button" className="btn mt-4" onClick={onClearFilters}>Clear filters</button>}
        </section>
      ) : tab === 'cash-flow' ? (
        <>
          <CashFlowReport
            scope={scope}
            report={report}
            options={options}
            catalog={catalog}
            viewKey={viewKey}
            chart={chart}
            onChartChange={onChartChange}
            onExploreTab={onExploreTab}
            hasFilters={hasFilters}
            onClearFilters={onClearFilters}
            filter={filter}
            version={version}
            onChanged={onChanged}
            onFilterTag={onFilterTag}
          />
          <CoverageNotes report={report} />
        </>
      ) : (
        <>
          <SpendingIncomeReport
            key={tab}
            scope={scope}
            report={report}
            tab={tab}
            options={options}
            catalog={catalog}
            viewKey={viewKey}
            chart={chart}
            onChartChange={onChartChange}
            layout={layout}
            onLayoutChange={onLayoutChange}
            filter={filter}
            version={version}
            onChanged={onChanged}
            onFilterTag={onFilterTag}
          />
          <CoverageNotes report={report} />
        </>
      )}
    </>
  )
}

// CoverageNotes tells when the chosen range starts before the first known
// flow (or any ledger history), both with rows and on empty results.
function CoverageNotes({ report }: { report: ReportSummary }) {
  const flows = report.flows_from && report.flows_from > report.from ? report.flows_from : null
  const history = report.history_from && report.history_from > report.from && report.history_from !== report.flows_from
    ? report.history_from
    : null
  if (!flows && !history) return null
  return (
    <div className="mt-1 text-xs text-sub">
      {flows && <p className="mt-1">History starts <DateDisplay value={flows} />.</p>}
      {history && <p className="mt-1">Ledger history starts <DateDisplay value={history} />.</p>}
    </div>
  )
}


