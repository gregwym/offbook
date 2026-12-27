import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { SlidersHorizontal, X } from 'lucide-react'
import { useBook } from '../hooks/useBook'
import { useReportOptions, useReportSummary } from '../hooks/useReportsData'
import { LoadFailed } from '../components/LoadFailed'
import { NoHousehold } from '../components/NoHousehold'
import { PageHeader } from '../components/PageHeader'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { FiltersDialog } from '../components/reports/FiltersDialog'
import { ReportSummaryView } from '../components/reports/ReportSummaryView'
import { type PeriodChoice, periodOf, readChoice, writeChoice } from '../lib/period'
import {
  buildReportQuery,
  clearReportFilters,
  EMPTY_REPORT_FILTERS,
  filterChips,
  filterCount,
  GROUP_BY_OPTIONS,
  groupByLabel,
  intervalNotice,
  readReportView,
  removeReportFilter,
  REPORT_TABS,
  REQUESTED_INTERVALS,
  requestedInterval,
  scopedReportParams,
  withReportScope,
  writeReportBarLayout,
  writeReportChart,
  writeReportFilters,
  writeReportGroupBy,
  writeReportInterval,
  writeReportTab,
} from '../lib/reports'
import { todayISO } from '../lib/today'
import type { ReportGroupBy } from '../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'

type SetParams = ReturnType<typeof useSearchParams>[1]

// ReportsPage is the Reports surface of the active book. The date choice,
// tab, grouping, interval preference and shared filters live in the address
// so a reload or a trip to a detail and back restores them. It is not mounted
// in the navigation yet; a later batch adds saved views on top of the same
// summary query and the personal drill-down.
export function ReportsPage() {
  const { scope, ready, householdMissing } = useBook()
  const [params, setParams] = useSearchParams()
  if (householdMissing) return <NoHousehold />
  if (!ready) return <div className="card empty" role="status">Loading…</div>
  // Keyed by book: switching remounts the view with the new book's own
  // state. The view ignores an address that belongs to the other book.
  return <ReportsView key={scope} scope={scope} params={params} setParams={setParams} />
}

function ReportsView({ scope, params, setParams }: { scope: Scope; params: URLSearchParams; setParams: SetParams }) {
  const optionsResult = useReportOptions(scope)
  const options = optionsResult.state === 'ready' ? optionsResult.data : null
  const [filtersOpen, setFiltersOpen] = useState(false)
  // Bumped after a transaction is edited in a drill-down so the summary and
  // the open detail list reload with the ledger's new figures.
  const [version, setVersion] = useState(0)
  const scoped = scopedReportParams(params, scope)
  const viewParams = scoped.params

  // An address left over from the other book is cleared after this view has
  // mounted with clean defaults, so it neither shows old conditions nor sends
  // them to the new book.
  useEffect(() => {
    if (scoped.stale) setParams(new URLSearchParams(), { replace: true })
  }, [scoped.stale, setParams])

  const choice = readChoice(viewParams)
  const view = readReportView(viewParams, scope)
  const start = options?.history_from ?? null
  // All time needs the first day with data from the options response. Other
  // choices are known immediately.
  const period = choice.key === 'all' && !options ? null : periodOf(choice, todayISO(), start)
  const query = period ? buildReportQuery(period, view, scope) : null
  const summary = useReportSummary(scope, query, version)
  const update = (change: (now: URLSearchParams) => URLSearchParams) =>
    setParams((now) => withReportScope(change(scopedReportParams(now, scope).params), scope), { replace: true })

  const pickPeriod = (next: PeriodChoice) => update((now) => writeChoice(now, next))
  const personal = scope !== SCOPE_HOUSEHOLD
  const chips = filterChips(view.filters, options, scope)
  const count = filterCount(view.filters)
  const notice = period && summary.report ? intervalNotice(requestedInterval(period, view), summary.report.every) : null
  const days = period?.label.replace(/(?<!–) /g, '\u00a0')

  return (
    <div>
      <PageHeader title="Reports" pinned sub={period ? <span>{days}</span> : undefined}>
        {period && (
          <PeriodPicker
            name="Report period"
            choice={choice}
            period={period}
            start={start}
            onChange={pickPeriod}
            note="Both days are included. The report keeps your chosen interval when it fits the full range."
          />
        )}
      </PageHeader>

      <div className="mt-2 flex flex-wrap items-center justify-between gap-2 border-b border-stroke">
        <div role="tablist" aria-label="Report view" className="tabbar border-b-0">
          {REPORT_TABS.map((tab) => (
            <button
              key={tab.value}
              type="button"
              role="tab"
              aria-selected={view.tab === tab.value}
              onClick={() => update((now) => writeReportTab(now, tab.value))}
            >
              {tab.label}
            </button>
          ))}
        </div>
        <button
          type="button"
          className="btn btn-sm mb-1.5"
          disabled={!options}
          onClick={() => setFiltersOpen(true)}
          aria-haspopup="dialog"
        >
          <SlidersHorizontal size={15} aria-hidden="true" /> Filters{count > 0 ? ` · ${count}` : ''}
        </button>
      </div>

      {chips.length > 0 && (
        <div className="mt-3 flex flex-wrap items-center gap-2">
          {chips.map((chip) => (
            <button
              key={chip.key}
              type="button"
              className="badge badge-accent"
              aria-label={`Remove ${chip.text}`}
              title={`Remove ${chip.label} filter`}
              onClick={() => update((now) => removeReportFilter(now, chip.key, scope))}
            >
              {chip.text} <X size={12} aria-hidden="true" />
            </button>
          ))}
          <button type="button" className="link text-xs" onClick={() => update(clearReportFilters)}>Clear all</button>
        </div>
      )}

      {!personal && (
        <p className="mt-3 text-xs text-sub">Shared accounts only · Balance-only accounts are excluded.</p>
      )}

      {optionsResult.state === 'error' && <LoadFailed what="report filters" retry={optionsResult.retry} />}

      {period && (
        <div className="mt-4 flex flex-wrap items-center justify-between gap-2">
          <label className="flex items-center gap-2 text-xs text-sub">
            Interval
            <select
              aria-label="Interval"
              className="input input-sm"
              value={view.interval}
              onChange={(event) => update((now) => writeReportInterval(now, event.target.value as typeof view.interval))}
            >
              {REQUESTED_INTERVALS.map((interval) => (
                <option key={interval.value} value={interval.value}>{interval.label}</option>
              ))}
            </select>
          </label>
          {personal ? (
            // Cash Flow Trend is always Income vs. spending; grouping belongs
            // to the Sankey and the side lists around it.
            view.tab !== 'cash-flow' || view.chart !== 'trend' ? (
              <label className="flex items-center gap-2 text-xs text-sub">
                Group by
                <select
                  aria-label="Group by"
                  className="input input-sm"
                  value={view.groupBy}
                  onChange={(event) => update((now) => writeReportGroupBy(now, event.target.value as ReportGroupBy))}
                >
                  {GROUP_BY_OPTIONS.map((option) => (
                    <option key={option.value} value={option.value}>{option.label}</option>
                  ))}
                </select>
              </label>
            ) : null
          ) : (
            <span className="text-xs text-sub">By {groupByLabel('category').toLowerCase()}</span>
          )}
        </div>
      )}

      {!period && optionsResult.state === 'loading' && (
        <div className="card empty mt-4" role="status">Loading…</div>
      )}
      {notice && <p role="status" className="note note-info mt-3">{notice}</p>}
      {summary.error && <LoadFailed what={period ? `reports for ${period.label}` : 'reports'} retry={summary.retry} />}
      {summary.loading && !summary.report && <div className="card empty mt-4" role="status">Loading…</div>}
      {summary.report && (
        <ReportSummaryView
          scope={scope}
          report={summary.report}
          tab={view.tab}
          options={options}
          chart={view.chart}
          hasFilters={count > 0}
          onClearFilters={() => update(clearReportFilters)}
          onChartChange={(next) => update((now) => writeReportChart(now, next, view.tab))}
          onExploreTab={(next) => update((now) => writeReportTab(now, next))}
          layout={view.style}
          onLayoutChange={(next) => update((now) => writeReportBarLayout(now, next))}
          filter={query ? query.filter : EMPTY_REPORT_FILTERS}
          version={version}
          onChanged={() => setVersion((n) => n + 1)}
          onFilterTag={(tag) => update((now) => writeReportFilters(now, { ...view.filters, tag }, scope))}
        />
      )}

      {filtersOpen && options && (
        <FiltersDialog
          scope={scope}
          options={options}
          filters={view.filters}
          onApply={(next) => {
            setFiltersOpen(false)
            update((now) => writeReportFilters(now, next, scope))
          }}
          onClose={() => setFiltersOpen(false)}
        />
      )}
    </div>
  )
}
