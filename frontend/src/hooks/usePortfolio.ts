import { useCallback, useEffect, useState } from 'react'
import { type ActivityQuery, getPortfolio, getPortfolioActivity, type PortfolioQuery } from '../api/portfolio'
import type { Portfolio, PortfolioActivity } from '../types/portfolio'
import type { Scope } from '../types/scope'

// usePortfolio loads the investment report of some days. While other days or
// another account load, the last report stays and `loading` is true. Without a
// query it loads nothing.
export function usePortfolio(scope: Scope, query: PortfolioQuery | null) {
  const [loaded, setLoaded] = useState<{ key: string; scope: Scope; report: Portfolio | null } | null>(null)
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const key = query && [scope, query.from, query.to, query.interval, query.account_id, attempt].join()

  useEffect(() => {
    if (!query || !key) return
    let cancelled = false
    void getPortfolio(scope, query).catch(() => null).then((report) => {
      if (!cancelled) setLoaded({ key, scope, report })
    })
    return () => { cancelled = true }
    // The key says when the query changes; it is a new object on every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])

  const loading = loaded?.key !== key
  return {
    report: loaded?.scope === scope ? loaded.report : null,
    loading,
    failed: !loading && loaded?.report === null,
    retry,
  }
}

const PAGE = 50

// useActivity lists the entries of a report, a page at a time.
export function useActivity(scope: Scope, query: ActivityQuery, limit = PAGE) {
  const [loaded, setLoaded] = useState<{ key: string; items: PortfolioActivity[]; total: number; failed: boolean } | null>(null)
  const [wanted, setWanted] = useState({ key: '', offset: 0, attempt: 0 })
  const key = [scope, query.from, query.to, query.interval, query.account_id, query.asset_id, query.kind, query.day, limit].join()
  const { offset, attempt } = wanted.key === key ? wanted : { offset: 0, attempt: 0 }

  useEffect(() => {
    let cancelled = false
    void getPortfolioActivity(scope, { ...query, limit, offset })
      .then(({ data, total }) => ({ data, total, failed: false }), () => ({ data: [], total: 0, failed: true }))
      .then(({ data, total, failed }) => {
        if (cancelled) return
        setLoaded((now) => {
          const before = now?.key === key ? now.items.slice(0, offset) : []
          return { key, items: [...before, ...data], total: failed ? before.length : total, failed }
        })
      })
    return () => { cancelled = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, offset, attempt])

  const now = loaded?.key === key ? loaded : null
  return {
    items: now?.items ?? null,
    total: now?.total ?? 0,
    failed: now?.failed ?? false,
    retry: () => setWanted({ key, offset, attempt: attempt + 1 }),
    more: now && now.items.length < now.total ? () => setWanted({ key, offset: now.items.length, attempt }) : undefined,
  }
}
