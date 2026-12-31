import { useEffect, useMemo, useState } from 'react'
import { useLocation, useSearchParams } from 'react-router-dom'
import { Bookmark, SlidersHorizontal, X } from 'lucide-react'
import { useBook } from '../hooks/useBook'
import { useCategoryViewKey } from '../hooks/useCategoryGroups'
import { useReportOptions, useReportSummary } from '../hooks/useReportsData'
import { LoadFailed } from '../components/LoadFailed'
import { NoHousehold } from '../components/NoHousehold'
import { PageHeader } from '../components/PageHeader'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { FiltersDialog } from '../components/reports/FiltersDialog'
import { ReportSummaryView } from '../components/reports/ReportSummaryView'
import { SavedReportsDialog } from '../components/reports/SavedReportsDialog'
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
  type ReportViewState,
} from '../lib/reports'
import {
  filtersEqual,
  filtersPermitted,
  hasReportViewParams,
  readRecentReportQuery,
  reportQueryFromState,
  reportStateFromQuery,
  reportViewParams,
  sanitizeFilters,
  writeRecentReportQuery,
} from '../lib/reportSavedViews'
import { categoryCatalog } from '../lib/categoryTree'
import { todayISO } from '../lib/today'
import { useAuthStore } from '../store/authStore'
import { useCategoriesStore } from '../store/categoriesStore'
import type { ReportGroupBy } from '../types/reports'
import type { CategoryCatalog } from '../lib/categoryTree'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'

type SetParams = ReturnType<typeof useSearchParams>[1]

// ReportsPage is the Reports surface of the active book. The date choice,
// tab, grouping, interval preference and shared filters live in the address
// so a reload or a trip to a detail and back restores them. Saved and recent
// views stay in this browser for one user and book, and are checked against
// the current options before they are shown or applied.
export function ReportsPage() {
  const { scope, ready, householdMissing } = useBook()
  const userId = useAuthStore((state) => state.user?.id ?? null)
  const categories = useCategoriesStore((state) => state.categories)
  const fetchCategories = useCategoriesStore((state) => state.fetch)
  const categoryViewKey = useCategoryViewKey(scope)
  const [params, setParams] = useSearchParams()
  const catalog = useMemo(() => categoryCatalog(categories), [categories])
  useEffect(() => {
    if (ready && !householdMissing) void fetchCategories()
  }, [ready, householdMissing, fetchCategories])
  if (householdMissing) return <NoHousehold />
  if (!ready) return <div className="card empty" role="status">Loading…</div>
  // Keyed by user and book: switching either remounts the view with that
  // book's own saved and recent state, never the previous user's.
  return (
    <ReportsView
      key={`${scope}:${userId ?? 'anonymous'}`}
      scope={scope}
      userId={userId}
      params={params}
      setParams={setParams}
      catalog={catalog}
      categoryViewKey={categoryViewKey}
    />
  )
}

function ReportsView({ scope, userId, params, setParams, catalog, categoryViewKey }: {
  scope: Scope
  userId: number | null
  params: URLSearchParams
  setParams: SetParams
  catalog: CategoryCatalog
  categoryViewKey: string
}) {
  const optionsResult = useReportOptions(scope)
  const options = optionsResult.state === 'ready' ? optionsResult.data : null
  const location = useLocation()
  const locationState = location.state && typeof location.state === 'object'
    ? location.state as Record<string, unknown>
    : null
  const viewKey = `${scope}:${userId ?? 'anonymous'}`
  // A marked history entry already resolved its view, even when its address
  // is bare (the default This month view). Only a fresh navigation to a bare
  // address restores the recent view.
  const hasResolved = locationState?.reportsViewKey === viewKey
  const resolvedState = useMemo(
    () => ({ ...(locationState ?? {}), reportsViewKey: viewKey }),
    [locationState, viewKey],
  )
  const [filtersOpen, setFiltersOpen] = useState(false)
  const [savedOpen, setSavedOpen] = useState(false)
  // Bumped after a transaction is edited in a drill-down so the summary and
  // the open detail list reload with the ledger's new figures.
  const [version, setVersion] = useState(0)
  // Refresh id started after an edit. Edited values (a newly used category or
  // tag) are checked against options once that refresh answers, not by an
  // earlier refresh that may have been in flight while the edit saved.
  const [optionsRefresh, setOptionsRefresh] = useState<number | null>(null)
  // Bumped when a saved view is opened so chart selections start fresh.
  const [viewEpoch, setViewEpoch] = useState(0)

  const scoped = scopedReportParams(params, scope)
  const addressParams = scoped.stale ? new URLSearchParams() : scoped.params
  const hasAddressView = !scoped.stale && hasReportViewParams(scoped.params)
  const recentRaw = !hasAddressView && !hasResolved && userId != null
    ? readRecentReportQuery(userId, scope)
    : null
  const recent = recentRaw ? reportStateFromQuery(recentRaw, scope) : null
  const recentHasFilters = recent ? filterCount(recent.view.filters) > 0 : false
  const recentPending = recent != null && recentHasFilters && options == null
  const recentAllowed = recent != null
    && (!recentHasFilters || (options != null && filtersPermitted(recent.view.filters, scope, options)))

  let choice: PeriodChoice
  let baseView: ReportViewState
  if (recent) {
    if (recentPending || recentAllowed) {
      choice = recent.choice
      baseView = recent.view
    } else {
      const empty = new URLSearchParams()
      choice = readChoice(empty)
      baseView = readReportView(empty, scope)
    }
  } else {
    choice = readChoice(addressParams)
    baseView = readReportView(addressParams, scope)
  }
  const addressHasFilters = !recent && hasAddressView && filterCount(baseView.filters) > 0
  const pendingOptions = recentPending || (addressHasFilters && options == null)
  const resolved = !pendingOptions
  const awaitingEditedOptions = optionsRefresh != null && optionsResult.completedRefresh < optionsRefresh
  const view = options && !awaitingEditedOptions
    ? { ...baseView, filters: sanitizeFilters(baseView.filters, scope, options) }
    : baseView
  // While filters wait for the options that can permit them, never show old
  // names, chips or counts. Once options arrive only permitted filters remain.
  const displayFilters = pendingOptions ? EMPTY_REPORT_FILTERS : view.filters
  const start = options?.history_from ?? null
  const period = choice.key === 'all' && !options ? null : periodOf(choice, todayISO(), start)
  const query = period && resolved ? buildReportQuery(period, view, scope) : null
  const summary = useReportSummary(scope, query, version)

  // Write the address and this user's recent view together. In particular,
  // going back to the default (a bare address) must not let the previous
  // filtered recent view come back on the next render.
  const commitParams = (next: URLSearchParams) => {
    if (userId != null) {
      const parsed = scopedReportParams(next, scope).params
      writeRecentReportQuery(
        userId,
        scope,
        reportQueryFromState(readChoice(parsed), readReportView(parsed, scope), scope),
      )
    }
    setParams(next, { replace: true, state: resolvedState })
  }
  // Controls edit the view that is currently on screen, including a recent
  // view still waiting for its options before it is written to the address.
  const currentParams = reportViewParams(choice, view, scope)
  const update = (change: (now: URLSearchParams) => URLSearchParams) =>
    commitParams(withReportScope(change(currentParams), scope))

  const canonicalQuery = reportQueryFromState(choice, view, scope)
  const filtersChanged = hasAddressView && options != null && !filtersEqual(view.filters, baseView.filters)
  const shouldSyncUrl = resolved && (scoped.stale || (!hasAddressView && recent != null) || filtersChanged)
  const shouldMarkResolved = resolved && !hasResolved
  const desiredUrl = withReportScope(new URLSearchParams(canonicalQuery), scope).toString()
  const currentUrl = params.toString()

  // A restored recent view replaces a bare address so a reload or Back keeps
  // it. A stale address from the other book is replaced with this book's view.
  // Filters refused by the current options are removed from the address. Every
  // resolved entry is marked so Back can return to a default view later.
  useEffect(() => {
    if (!resolved) return
    if (!shouldSyncUrl && !shouldMarkResolved) return
    const nextUrl = shouldSyncUrl ? desiredUrl : currentUrl
    setParams(new URLSearchParams(nextUrl), { replace: true, state: resolvedState })
  }, [resolved, shouldSyncUrl, shouldMarkResolved, currentUrl, desiredUrl, setParams, resolvedState])

  // Remember the last valid view of this user and book for returning from
  // navigation. An invalid recent view clears itself instead of coming back.
  useEffect(() => {
    if (!resolved || userId == null) return
    writeRecentReportQuery(userId, scope, canonicalQuery)
  }, [resolved, userId, scope, canonicalQuery])

  const pickPeriod = (next: PeriodChoice) => update((now) => writeChoice(now, next))
  const personal = scope !== SCOPE_HOUSEHOLD
  const chips = filterChips(displayFilters, options, scope)
  const count = filterCount(displayFilters)
  const notice = period && summary.report ? intervalNotice(requestedInterval(period, view), summary.report.every) : null
  const days = period?.label.replace(/(?<!–) /g, '\u00a0')
  const waitingForOptions = pendingOptions && optionsResult.state === 'loading'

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
        {userId != null && (
          <button
            type="button"
            className="btn"
            aria-label="Saved reports"
            onClick={() => {
              optionsResult.refresh()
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
              onClick={() => update((now) => removeReportFilter(now, chip.key, scope))}
            >
              {chip.text} <X size={12} aria-hidden="true" />
            </button>
          ))}
          <button type="button" className="link text-xs" onClick={() => update(clearReportFilters)}>Clear all</button>
        </div>
      )}

      {!personal && (
        <p className="mt-3 text-xs text-sub">Shared accounts only · Every shared account counts in totals; names come only from fully visible accounts.</p>
      )}

      {optionsResult.state === 'error' && <LoadFailed what="report filters" retry={optionsResult.retry} />}
      {awaitingEditedOptions && optionsResult.refreshFailed && (
        <LoadFailed what="report filters" retry={() => setOptionsRefresh(optionsResult.refresh())} />
      )}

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

      {!summary.report && !summary.error && (summary.loading || waitingForOptions || (!period && optionsResult.state === 'loading')) && (
        <div className="card empty mt-4" role="status">Loading…</div>
      )}
      {notice && <p role="status" className="note note-info mt-3">{notice}</p>}
      {summary.error && <LoadFailed what={period ? `reports for ${period.label}` : 'reports'} retry={summary.retry} />}
      {summary.report && (
        <ReportSummaryView
          key={`${scope}:${viewEpoch}`}
          scope={scope}
          report={summary.report}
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
            setOptionsRefresh(optionsResult.refresh())
          }}
          onFilterTag={(tag) => update((now) => writeReportFilters(now, { ...view.filters, tag }, scope))}
        />
      )}

      {filtersOpen && options && (
        <FiltersDialog
          scope={scope}
          options={options}
          catalog={catalog}
          filters={view.filters}
          onApply={(next) => {
            setFiltersOpen(false)
            update((now) => writeReportFilters(now, next, scope))
          }}
          onClose={() => setFiltersOpen(false)}
        />
      )}

      {savedOpen && userId != null && (
        <SavedReportsDialog
          userId={userId}
          scope={scope}
          options={
            optionsResult.state === 'ready' && !optionsResult.refreshing && !optionsResult.refreshFailed
              ? optionsResult.data
              : null
          }
          optionsFailed={optionsResult.refreshFailed}
          onRetryOptions={optionsResult.refresh}
          choice={choice}
          view={view}
          onApply={(nextChoice, nextView) => {
            setSavedOpen(false)
            commitParams(withReportScope(reportViewParams(nextChoice, nextView, scope), scope))
            setVersion((n) => n + 1)
            setViewEpoch((n) => n + 1)
          }}
          onClose={() => setSavedOpen(false)}
        />
      )}
    </div>
  )
}
