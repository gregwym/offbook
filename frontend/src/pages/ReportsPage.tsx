import { useEffect, useMemo, useState } from 'react'
import { Bookmark, SlidersHorizontal, X } from 'lucide-react'
import { useBook } from '../hooks/useBook'
import { useCategoryViewKey } from '../hooks/useCategoryGroups'
import { useKeptView } from '../hooks/useKeptView'
import { useReportOptions, useReportSummary } from '../hooks/useReportsData'
import { BackLink } from '../components/BackLink'
import { LoadFailed } from '../components/LoadFailed'
import { NoHousehold } from '../components/NoHousehold'
import { PageHeader } from '../components/PageHeader'
import { ScopeSwitch } from '../components/ScopeSwitch'
import { StaleNote } from '../components/StaleNote'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { FiltersDialog } from '../components/reports/FiltersDialog'
import { ReportSummaryView } from '../components/reports/ReportSummaryView'
import { SavedReportsDialog } from '../components/reports/SavedReportsDialog'
import { useAccountViews } from '../store/accountViewsStore'
import { type PeriodChoice, periodOf, readChoice, writeChoice } from '../lib/period'
import {
  buildReportQuery,
  clearReportFilters,
  EMPTY_REPORT_FILTERS,
  filterChips,
  filterCount,
  GROUP_BY_OPTIONS,
  intervalNotice,
  readReportView,
  removeReportFilter,
  REPORT_TABS,
  REQUESTED_INTERVALS,
  requestedInterval,
  writeReportBarLayout,
  writeReportChart,
  writeReportFilters,
  writeReportGroupBy,
  writeReportInterval,
  writeReportTab,
} from '../lib/reports'
import {
  filtersEqual,
  reportViewParams,
  sanitizeFilters,
} from '../lib/reportSavedViews'
import { categoryCatalog } from '../lib/categoryTree'
import { useOrigin } from '../lib/origin'
import { outdated } from '../lib/readCache'
import { todayISO } from '../lib/today'
import { useAuthStore } from '../store/authStore'
import { useCategoriesStore } from '../store/categoriesStore'
import type { ReportGroupBy } from '../types/reports'
import type { CategoryCatalog } from '../lib/categoryTree'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'

// ReportsPage is the Reports surface of the active book. The date choice,
// tab, grouping, interval preference and shared filters live in the address
// so a reload or a trip to a detail and back restores them, and are remembered
// for the next visit (lib/keptViews.ts). Filters are checked against the
// current options before they are shown or applied.
export function ReportsPage() {
  const { scope, ready, householdMissing } = useBook()
  const userId = useAuthStore((state) => state.user?.id ?? null)
  const categories = useCategoriesStore((state) => state.categories)
  const fetchCategories = useCategoriesStore((state) => state.fetch)
  const categoryViewKey = useCategoryViewKey(scope)
  useAccountViews(userId)
  const catalog = useMemo(() => categoryCatalog(categories), [categories])
  useEffect(() => {
    if (ready && !householdMissing) void fetchCategories()
  }, [ready, householdMissing, fetchCategories])
  if (householdMissing) {
    return (
      <div>
        <PageHeader title="Reports" scope={<ScopeSwitch />} />
        <NoHousehold />
      </div>
    )
  }
  if (!ready) {
    return (
      <div>
        <PageHeader title="Reports" scope={<ScopeSwitch />} />
        <div className="card empty" role="status">Loading…</div>
      </div>
    )
  }
  // Keyed by user only: switching book keeps the page mounted, with its
  // shared time and per-page view, while the data follows the new book.
  return (
    <ReportsView
      key={userId ?? 'anonymous'}
      scope={scope}
      userId={userId}
      catalog={catalog}
      categoryViewKey={categoryViewKey}
    />
  )
}

function ReportsView({ scope, userId, catalog, categoryViewKey }: {
  scope: Scope
  userId: number | null
  catalog: CategoryCatalog
  categoryViewKey: string
}) {
  const [params, update] = useKeptView('reports')
  const origin = useOrigin()
  const optionsResult = useReportOptions(scope)
  const options = optionsResult.data ?? null
  const optionsCurrent = optionsResult.current
  const [filtersOpen, setFiltersOpen] = useState(false)
  const [savedOpen, setSavedOpen] = useState(false)
  const [seenScope, setSeenScope] = useState(scope)
  const switched = seenScope !== scope
  // Bumped after a transaction is edited in a drill-down so the open detail
  // list reloads with the ledger's new figures, as the summary does.
  const [version, setVersion] = useState(0)
  // Bumped when a saved view is opened so chart selections start fresh.
  const [viewEpoch, setViewEpoch] = useState(0)

  const choice = readChoice(params)
  const asked = useMemo(() => readReportView(params), [params])
  // While filters wait for the options that can permit them, never show old
  // names, chips or counts. Once options arrive only permitted filters remain.
  // Options from before an edit may lack a value it just introduced.
  const pendingOptions = options == null && filterCount(asked.filters) > 0
  const baseView = useMemo(
    () => (options && optionsCurrent ? { ...asked, filters: sanitizeFilters(asked.filters, options) } : asked),
    [asked, options, optionsCurrent],
  )
  // The other book has no account of this one: drop its account filter before
  // building a query for the new book. The effect below saves that removal;
  // switching back does not bring the account filter back.
  const view = switched ? { ...baseView, filters: { ...baseView.filters, accounts: [] } } : baseView
  // Wait for the address to drop the old account filter before accepting the
  // new book, and close any dialog open in the old book right away.
  if (switched && asked.filters.accounts.length === 0) {
    setSeenScope(scope)
    setFiltersOpen(false)
    setSavedOpen(false)
  }
  useEffect(() => {
    if (!switched) return
    update((now) => {
      const current = readReportView(now)
      return writeReportFilters(now, { ...current.filters, accounts: [] })
    })
  }, [switched, update])
  const displayFilters = pendingOptions ? EMPTY_REPORT_FILTERS : view.filters
  const start = options?.history_from ?? null
  const chosen = periodOf(choice, todayISO(), start)
  const period = choice.key === 'all' && !options ? null : chosen
  const query = period && !pendingOptions ? buildReportQuery(period, view) : null
  const summary = useReportSummary(scope, query)
  const report = summary.data
  const summaryFailed = summary.error != null && !report
  const reload = () => {
    optionsResult.reload()
    summary.reload()
  }

  // Filters refused by the current options leave the address too.
  const refused = !filtersEqual(view.filters, asked.filters)
  useEffect(() => {
    if (refused) update((now) => writeReportFilters(now, view.filters))
  }, [refused, update, view.filters])

  const pickPeriod = (next: PeriodChoice) => update((now) => writeChoice(now, next))
  const chips = filterChips(displayFilters, options)
  const count = filterCount(displayFilters)
  const notice = period && report ? intervalNotice(requestedInterval(period, view), report.every) : null
  const days = chosen.label.replace(/(?<!–) /g, '\u00a0')
  const optionsFailed = optionsResult.error != null && !options

  return (
    <div>
      {origin && <BackLink to={origin.path} label={origin.label} />}
      <PageHeader
        title="Reports"
        pinned
        sub={period ? <span>{days}{outdated(summary) && ' · Updating…'}</span> : undefined}
        time={<PeriodPicker
          name="Report period"
          choice={choice}
          period={chosen}
          start={start}
          onChange={pickPeriod}
          note="Both days are included. The report keeps your chosen interval when it fits the full range."
        />}
        scope={<ScopeSwitch />}
      >
        {userId != null && (
          <button
            type="button"
            className="btn"
            aria-label="Saved reports"
            onClick={() => {
              optionsResult.reload()
              setSavedOpen(true)
            }}
          >
            <Bookmark size={16} aria-hidden="true" />
            <span className="max-sm:hidden">Saved reports</span>
          </button>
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
              onClick={() => update((now) => removeReportFilter(now, chip.key))}
            >
              {chip.text} <X size={12} aria-hidden="true" />
            </button>
          ))}
          <button type="button" className="link text-xs" onClick={() => update(clearReportFilters)}>Clear all</button>
        </div>
      )}

      {scope === SCOPE_HOUSEHOLD && (
        <p className="mt-3 text-xs text-sub">Shared accounts only · Every shared account counts. Other members’ transactions are listed only from fully visible accounts.</p>
      )}

      {optionsFailed && <LoadFailed what="report filters" retry={optionsResult.reload} />}
      <div className="mt-3 empty:hidden"><StaleNote answers={[optionsResult, summary]} retry={reload} /></div>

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
          {/* Cash Flow Trend is always Income vs. spending; grouping belongs to
              the Sankey and the side lists around it. */}
          {(view.tab !== 'cash-flow' || view.chart !== 'trend') && (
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
          )}
        </div>
      )}

      {!report && !summaryFailed && !optionsFailed && (
        <div className="card empty mt-4" role="status">Loading…</div>
      )}
      {notice && <p role="status" className="note note-info mt-3">{notice}</p>}
      {summaryFailed && <LoadFailed what={period ? `reports for ${period.label}` : 'reports'} retry={summary.reload} />}
      {report && (
        <ReportSummaryView
          key={`${scope}:${viewEpoch}`}
          scope={scope}
          report={report}
          catalog={catalog}
          viewKey={categoryViewKey}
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
          onChanged={() => {
            setVersion((n) => n + 1)
            reload()
          }}
          onFilterTag={(tag) => update((now) => writeReportFilters(now, { ...view.filters, tag }))}
        />
      )}

      {!switched && filtersOpen && options && (
        <FiltersDialog
          scope={scope}
          options={options}
          catalog={catalog}
          filters={view.filters}
          onApply={(next) => {
            setFiltersOpen(false)
            update((now) => writeReportFilters(now, next))
          }}
          onClose={() => setFiltersOpen(false)}
        />
      )}

      {!switched && savedOpen && userId != null && (
        <SavedReportsDialog
          userId={userId}
          scope={scope}
          options={
            optionsResult.loading || optionsResult.error != null ? null : options
          }
          optionsFailed={!optionsResult.loading && optionsResult.error != null}
          onRetryOptions={optionsResult.reload}
          choice={choice}
          view={view}
          onApply={(nextChoice, nextView) => {
            setSavedOpen(false)
            update(() => reportViewParams(nextChoice, nextView))
            setViewEpoch((n) => n + 1)
          }}
          onClose={() => setSavedOpen(false)}
        />
      )}
    </div>
  )
}
