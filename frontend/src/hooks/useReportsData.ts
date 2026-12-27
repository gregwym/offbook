// useReportsData loads the Reports options and the summary of the chosen
// view. Every load is keyed by the scope and the full query, so a late answer
// or the previous book's figures are never shown under the new choice.
import { useCallback, useEffect, useState } from 'react'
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

export function useReportOptions(scope: Scope): ReportOptionsState & { retry: () => void } {
  const [loaded, setLoaded] = useState<LoadedOptions | null>(null)
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const key = `${scope}:${attempt}`

  useEffect(() => {
    let cancelled = false
    getReportOptions(scope).then(
      (data) => { if (!cancelled) setLoaded({ key, state: 'ready', data }) },
      () => { if (!cancelled) setLoaded({ key, state: 'error' }) },
    )
    return () => { cancelled = true }
  }, [scope, key])

  if (!loaded || loaded.key !== key) return { state: 'loading', retry }
  return loaded.state === 'ready'
    ? { state: 'ready', data: loaded.data, retry }
    : { state: 'error', retry }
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
