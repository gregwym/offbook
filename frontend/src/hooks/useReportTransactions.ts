// useReportTransactions loads the personal transactions behind one report
// selection. The base key covers the book and full query, so changing the
// selection or switching books drops the old rows at once. A refresh of the
// same selection (after an edit or Retry) keeps the rows on screen and reloads
// every page the user had already expanded, so closing the drawer returns to
// the same scroll position and range.
import { useCallback, useEffect, useRef, useState } from 'react'
import { getReportTransactions } from '../api/reports'
import { detailRequestParams, type ReportDetailQuery } from '../lib/reports'
import type { ReportDetails, ReportTransaction } from '../types/reports'
import type { Scope } from '../types/scope'

export const REPORT_DETAIL_PAGE_SIZE = 25

type Loaded = {
  baseKey: string
  details: ReportDetails
  rows: ReportTransaction[]
}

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
  const [loaded, setLoadedState] = useState<Loaded | null>(null)
  const loadedRef = useRef<Loaded | null>(null)
  const [failedKey, setFailedKey] = useState<string | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [more, setMore] = useState<More>({ key: '', loading: false, error: false })
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const baseKey = query
    ? JSON.stringify([
        scope, query.from, query.to, query.direction, query.groupBy, query.groupKey ?? '',
        query.filter.accounts, query.filter.categories, query.filter.merchant, query.filter.tag,
      ])
    : ''
  const requestKey = baseKey ? `${baseKey}:${version}:${attempt}` : ''
  const currentToken = useRef(requestKey)

  useEffect(() => {
    currentToken.current = requestKey
  }, [requestKey])

  useEffect(() => {
    if (!query || !requestKey) return
    let cancelled = false
    const previous = loadedRef.current
    // A refresh of the same selection re-reads the pages already expanded;
    // a new selection starts from the first page and never shows old rows.
    const keepCount = previous && previous.baseKey === baseKey ? previous.rows.length : 0
    const load = async () => {
      let page = await getReportTransactions(scope, detailRequestParams(query, REPORT_DETAIL_PAGE_SIZE, 0))
      if (cancelled) return
      let details = page
      let rows = page.data
      while (rows.length < keepCount && rows.length < page.total && page.data.length > 0) {
        const next = await getReportTransactions(scope, detailRequestParams(query, REPORT_DETAIL_PAGE_SIZE, rows.length))
        if (cancelled) return
        rows = [...rows, ...next.data]
        details = { ...details, total: next.total, amount_total: next.amount_total }
        page = next
      }
      if (cancelled) return
      const nextLoaded: Loaded = { baseKey, details, rows }
      loadedRef.current = nextLoaded
      setLoadedState(nextLoaded)
    }
    load().catch(() => {
      if (!cancelled) setFailedKey(requestKey)
    })
    return () => { cancelled = true }
    // The request key carries every query field, the scope, version and retry.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [requestKey])

  const current = loaded && loaded.baseKey === baseKey ? loaded : null
  const details = current?.details ?? null
  const rows = current?.rows ?? []
  const error = requestKey !== '' && failedKey === requestKey
  const moreNow = more.key === requestKey ? more : { key: requestKey, loading: false, error: false }

  const loadMore = useCallback(() => {
    if (!query || !details || !requestKey || moreNow.loading) return
    const offset = rows.length
    if (offset >= details.total) return
    const askingKey = requestKey
    setMore({ key: askingKey, loading: true, error: false })
    getReportTransactions(scope, detailRequestParams(query, REPORT_DETAIL_PAGE_SIZE, offset)).then(
      (page) => {
        setMore((previous) => previous.key === askingKey ? { ...previous, loading: false } : previous)
        if (currentToken.current !== askingKey) return
        const previous = loadedRef.current
        if (!previous || previous.baseKey !== baseKey) return
        const nextLoaded: Loaded = {
          baseKey,
          rows: [...previous.rows, ...page.data],
          details: { ...previous.details, total: page.total, amount_total: page.amount_total },
        }
        loadedRef.current = nextLoaded
        setLoadedState(nextLoaded)
      },
      () => {
        setMore((previous) => previous.key === askingKey ? { ...previous, loading: false, error: true } : previous)
      },
    )
  }, [query, details, requestKey, rows.length, moreNow.loading, scope, baseKey])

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
