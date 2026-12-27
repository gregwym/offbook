// useReportTransactions loads the personal transactions behind one report
// selection. The key covers the book, full query, refresh version and retry
// counter, so a late answer or the previous selection never shows under a new
// selection or after switching books.
import { useCallback, useEffect, useState } from 'react'
import { getReportTransactions } from '../api/reports'
import { detailRequestParams, type ReportDetailQuery } from '../lib/reports'
import type { ReportDetails, ReportTransaction } from '../types/reports'
import type { Scope } from '../types/scope'

export const REPORT_DETAIL_PAGE_SIZE = 25

type Loaded =
  | { key: string; state: 'ready'; details: ReportDetails; rows: ReportTransaction[] }
  | { key: string; state: 'error' }

type More = { key: string; loading: boolean; error: boolean }

export type ReportTransactionsState = {
  details: ReportDetails | null
  rows: ReportTransaction[]
  total: number
  amountTotal: string | null
  loading: boolean
  loadingMore: boolean
  moreError: boolean
  error: boolean
  hasMore: boolean
  retry: () => void
  loadMore: () => void
}

export function useReportTransactions(scope: Scope, query: ReportDetailQuery | null, version = 0): ReportTransactionsState {
  const [loaded, setLoaded] = useState<Loaded | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [more, setMore] = useState<More>({ key: '', loading: false, error: false })
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const base = query
    ? JSON.stringify([
        scope, query.from, query.to, query.direction, query.groupBy, query.groupKey ?? '',
        query.filter.accounts, query.filter.categories, query.filter.merchant, query.filter.tag,
      ])
    : ''
  const requestKey = base ? `${base}:${version}:${attempt}` : ''

  useEffect(() => {
    if (!query || !requestKey) return
    let cancelled = false
    // setState only runs in the callbacks, never synchronously in the effect body.
    getReportTransactions(scope, detailRequestParams(query, REPORT_DETAIL_PAGE_SIZE, 0)).then(
      (details) => {
        if (!cancelled) setLoaded({ key: requestKey, state: 'ready', details, rows: details.data })
      },
      () => { if (!cancelled) setLoaded({ key: requestKey, state: 'error' }) },
    )
    return () => { cancelled = true }
    // The key carries every field of query, the version and the retry counter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [requestKey])

  const current = loaded?.key === requestKey ? loaded : null
  const details = current?.state === 'ready' ? current.details : null
  const rows = current?.state === 'ready' ? current.rows : []
  const error = current?.state === 'error'
  const moreNow = more.key === requestKey ? more : { key: requestKey, loading: false, error: false }

  const loadMore = useCallback(() => {
    if (!query || !details || !requestKey || moreNow.loading) return
    const offset = rows.length
    if (offset >= details.total) return
    const askingKey = requestKey
    setMore({ key: askingKey, loading: true, error: false })
    getReportTransactions(scope, detailRequestParams(query, REPORT_DETAIL_PAGE_SIZE, offset)).then(
      (page) => {
        setLoaded((previous) => previous && previous.key === askingKey && previous.state === 'ready'
          ? {
              ...previous,
              rows: [...previous.rows, ...page.data],
              details: { ...previous.details, total: page.total, amount_total: page.amount_total },
            }
          : previous)
        setMore((previous) => previous.key === askingKey ? { ...previous, loading: false } : previous)
      },
      () => {
        setMore((previous) => previous.key === askingKey ? { ...previous, loading: false, error: true } : previous)
      },
    )
  }, [query, details, requestKey, rows.length, moreNow.loading, scope])

  return {
    details,
    rows,
    total: details?.total ?? 0,
    amountTotal: details?.amount_total ?? null,
    loading: query != null && !error && details == null,
    loadingMore: moreNow.loading,
    moreError: moreNow.error,
    error,
    hasMore: details != null && rows.length < details.total,
    retry,
    loadMore,
  }
}
