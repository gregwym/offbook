// useReportsData loads the Reports options and the summary of the chosen
// view. Every load is keyed by the scope and the full query, so a late answer
// or the previous book's figures are never shown under the new choice.
import { useCallback, useEffect, useRef, useState } from 'react'
import { getReportOptions, getReportSummary } from '../api/reports'
import { type ReportSummaryQuery, summaryRequestParams } from '../lib/reports'
import type { ReportOptions, ReportSummary } from '../types/reports'
import type { Scope } from '../types/scope'

export type ReportOptionsState =
  | { state: 'loading' }
  | { state: 'error' }
  | { state: 'ready'; data: ReportOptions }

type LoadedOptions =
  | { key: string; state: 'ready'; data: ReportOptions }
  | { key: string; state: 'error' }

export type ReportOptionsHandle = ReportOptionsState & {
  retry: () => void
  // refresh reloads the options without clearing the page's current data and
  // returns the id of this refresh so a caller can wait for that request.
  // Callers that need verified options (the saved reports dialog) wait for
  // refreshing to end and refreshFailed to stay false before using them.
  refresh: () => number
  refreshing: boolean
  refreshFailed: boolean
  // completedRefresh is the highest refresh id whose response was applied.
  // Initial loads after a retry also satisfy refreshes that a key change
  // abandoned. A failed or superseded refresh never advances it.
  completedRefresh: number
}

export function useReportOptions(scope: Scope): ReportOptionsHandle {
  const [loaded, setLoaded] = useState<LoadedOptions | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [refreshing, setRefreshing] = useState(false)
  const [refreshFailed, setRefreshFailed] = useState(false)
  const [completedRefresh, setCompletedRefresh] = useState(0)
  const [refreshRequest, setRefreshRequest] = useState<{ id: number; key: string } | null>(null)
  // An older response must not overwrite a newer refresh of the same options.
  const requestSeq = useRef(0)
  const refreshId = useRef(0)
  const startedRefresh = useRef(0)
  const retry = useCallback(() => {
    setRefreshing(false)
    setRefreshFailed(false)
    setAttempt((n) => n + 1)
  }, [])
  const key = `${scope}:${attempt}`
  const refresh = useCallback(() => {
    const id = ++refreshId.current
    setRefreshing(true)
    setRefreshFailed(false)
    setRefreshRequest({ id, key })
    return id
  }, [key])

  useEffect(() => {
    let cancelled = false
    const seq = ++requestSeq.current
    getReportOptions(scope).then(
      (data) => {
        if (cancelled || seq !== requestSeq.current) return
        setLoaded({ key, state: 'ready', data })
        setCompletedRefresh((current) => Math.max(current, startedRefresh.current))
      },
      () => { if (!cancelled && seq === requestSeq.current) setLoaded({ key, state: 'error' }) },
    )
    return () => { cancelled = true }
  }, [scope, key])

  useEffect(() => {
    if (!refreshRequest || refreshRequest.key !== key) return
    let cancelled = false
    const seq = ++requestSeq.current
    startedRefresh.current = refreshRequest.id
    getReportOptions(scope).then(
      (data) => {
        if (cancelled || seq !== requestSeq.current) return
        setLoaded({ key, state: 'ready', data })
        setCompletedRefresh(refreshRequest.id)
        setRefreshing(false)
        setRefreshFailed(false)
      },
      () => {
        if (cancelled || seq !== requestSeq.current) return
        // Refresh superseded the initial request. Without usable options the page needs Retry too.
        setLoaded((current) => current?.key === key ? current : { key, state: 'error' })
        setRefreshing(false)
        setRefreshFailed(true)
      },
    )
    return () => { cancelled = true }
  }, [scope, key, refreshRequest])

  const base: ReportOptionsState = !loaded || loaded.key !== key
    ? { state: 'loading' }
    : loaded.state === 'ready'
      ? { state: 'ready', data: loaded.data }
      : { state: 'error' }
  return { ...base, retry, refresh, refreshing, refreshFailed, completedRefresh }
}

export type ReportSummaryState = {
  report: ReportSummary | null
  loading: boolean
  error: boolean
  retry: () => void
}

type LoadedSummary =
  | { base: string; key: string; state: 'ready'; data: ReportSummary }
  | { base: string; key: string; state: 'error' }

export function useReportSummary(scope: Scope, query: ReportSummaryQuery | null, version = 0): ReportSummaryState {
  const [loaded, setLoaded] = useState<LoadedSummary | null>(null)
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const base = query
    ? JSON.stringify([
        scope, query.from, query.to, query.interval, query.groupBy,
        query.filter.accounts, query.filter.categories, query.filter.merchant, query.filter.tag,
      ])
    : ''
  const key = base ? `${base}:${version}:${attempt}` : ''

  useEffect(() => {
    if (!query || !key) return
    let cancelled = false
    getReportSummary(scope, summaryRequestParams(query)).then(
      (data) => { if (!cancelled) setLoaded({ base, key, state: 'ready', data }) },
      () => { if (!cancelled) setLoaded({ base, key, state: 'error' }) },
    )
    return () => { cancelled = true }
    // The key carries every field of query, the refresh version and the retry counter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])

  const current = loaded?.key === key ? loaded : null
  // A change of book, range or filter clears the report at once. Refreshing
  // the same query after an edit keeps it on screen until the new figures come.
  const report = loaded?.base === base && loaded.state === 'ready' ? loaded.data : null
  const error = current?.state === 'error'
  return { report, loading: query != null && !error && current?.state !== 'ready', error, retry }
}
