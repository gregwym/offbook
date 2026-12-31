// useReportTransactions loads the transactions behind one report
// selection. The base key covers the book and full query, so changing the
// selection or switching books drops the old rows at once. A refresh of the
// same selection (after an edit or Retry) keeps the rows on screen and reloads
// every page the user had already expanded, so closing the drawer returns to
// the same scroll position and range.
import { useCallback, useEffect, useState } from 'react'
import { getReportTransactions } from '../api/reports'
import { detailRequestParams, type ReportDetailQuery } from '../lib/reports'
import type { ReportDetails, ReportTransaction } from '../types/reports'
import type { Scope } from '../types/scope'

export const REPORT_DETAIL_PAGE_SIZE = 25

type Loaded = {
  baseKey: string
  requestKey: string
  details: ReportDetails
  rows: ReportTransaction[]
}

type More = { baseKey: string; query: ReportDetailQuery; error: boolean }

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
  const [failedKey, setFailedKey] = useState<string | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [more, setMore] = useState<More | null>(null)
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const baseKey = query
    ? JSON.stringify([
        scope, query.from, query.to, query.direction, query.groupBy, query.groupKey ?? '',
        query.categoryIDs ?? null,
        query.filter.accounts, query.filter.categories, query.filter.merchant, query.filter.tag,
      ])
    : ''
  const requestKey = baseKey ? `${baseKey}:${version}:${attempt}` : ''
  const current = loaded?.baseKey === baseKey ? loaded : null
  const details = current?.details ?? null
  const rows = current?.rows ?? []
  const error = requestKey !== '' && failedKey === requestKey
  const hasMore = !error && details != null && rows.length < details.total

  useEffect(() => {
    if (!query || !requestKey) return
    let cancelled = false
    // A refresh of the same selection re-reads the pages already expanded;
    // a new selection starts from the first page and never shows old rows.
    const keepCount = rows.length
    const load = async () => {
      let page = await getReportTransactions(scope, detailRequestParams(query, REPORT_DETAIL_PAGE_SIZE, 0))
      if (cancelled) return
      let details = page
      let rows = page.data
      while (rows.length < keepCount && rows.length < page.total && page.data.length > 0) {
        const next = await getReportTransactions(scope, detailRequestParams(query, REPORT_DETAIL_PAGE_SIZE, rows.length))
        if (cancelled) return
        rows = [...rows, ...next.data]
        details = next
        page = next
      }
      if (cancelled) return
      setLoaded({ baseKey, requestKey, details, rows })
      setMore((pending) => pending?.baseKey === baseKey && !pending.error && rows.length < details.total ? pending : null)
    }
    load().catch(() => {
      if (!cancelled) setFailedKey(requestKey)
    })
    return () => { cancelled = true }
    // The request key carries every query field, the scope, version and retry.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [requestKey])

  // A click during a refresh queues one page. Only the refreshed rows can
  // supply its offset, and starting another refresh cancels an older append.
  const ready = current?.requestKey === requestKey ? current : null
  const pending = more?.baseKey === baseKey ? more : null
  useEffect(() => {
    if (!ready || !pending || pending.error) return
    let cancelled = false
    const params = detailRequestParams(pending.query, REPORT_DETAIL_PAGE_SIZE, ready.rows.length)
    getReportTransactions(scope, params).then(
      (page) => {
        if (cancelled) return
        // The selection changed since the last page (an account's sharing level,
        // for one), so the rows on screen and this offset no longer fit. Re-read
        // the open pages; the pending click then loads the next one.
        const shown = ready.details
        if (page.total !== shown.total || page.amount_total !== shown.amount_total
          || page.reports_only_amount !== shown.reports_only_amount) {
          retry()
          return
        }
        setLoaded({ ...ready, rows: [...ready.rows, ...page.data], details: page })
        setMore(null)
      },
      () => {
        if (!cancelled) setMore({ ...pending, error: true })
      },
    )
    return () => { cancelled = true }
  }, [ready, pending, scope, retry])

  const loadingMore = pending != null && !pending.error
  const loadMore = () => {
    if (query && hasMore && !loadingMore) setMore({ baseKey, query, error: false })
  }

  return {
    details,
    rows,
    total: details?.total ?? 0,
    amountTotal: details?.amount_total ?? null,
    loading: query != null && !error && details == null,
    loadingMore,
    moreError: hasMore && pending?.error === true,
    error,
    hasMore,
    retry,
    loadMore,
  }
}
