import { useState } from 'react'
import { type ActivityQuery, getPortfolio, getPortfolioActivity, type PortfolioQuery } from '../api/portfolio'
import { outdated } from '../lib/readCache'
import type { PortfolioActivity } from '../types/portfolio'
import type { Scope } from '../types/scope'
import { useAnswer, useHeld } from './useAnswer'

// usePortfolio loads the investment report of some days. While other days or
// another account load, the last report stays and `loading` is true. Without a
// query it loads nothing.
export function usePortfolio(scope: Scope, query: PortfolioQuery | null) {
  const answer = useAnswer(
    query && [`${scope}/portfolio`, query.from, query.to, query.interval, query.account_id].join(),
    () => getPortfolio(scope, query!),
  )
  const report = useHeld(answer.data, scope)
  const failed = answer.error != null && answer.data === undefined
  return {
    report: report ?? null,
    loading: (query != null && answer.data === undefined && !failed) || outdated(answer),
    failed,
    answer,
    retry: answer.reload,
  }
}

const PAGE = 50

// useActivity lists the entries of a report, a page at a time. The first page
// is the one that is remembered; the pages opened after it stay as long as the
// list does not change.
export function useActivity(scope: Scope, query: ActivityQuery, limit = PAGE) {
  const key = [`${scope}/activity`, query.from, query.to, query.interval, query.account_id, query.asset_id, query.kind, query.day, limit].join()
  const first = useAnswer(key, () => getPortfolioActivity(scope, { ...query, limit, offset: 0 }))
  const [more, setMore] = useState<{ key: string; items: PortfolioActivity[]; total: number; failed: boolean } | null>(null)
  const total = first.data?.total ?? 0
  const added = more?.key === key && more.total === total ? more : null
  const items = first.data ? [...first.data.data, ...(added?.items ?? [])] : null

  const next = () => {
    const offset = items?.length ?? 0
    const keep = added?.items ?? []
    void getPortfolioActivity(scope, { ...query, limit, offset }).then(
      (page) => setMore({ key, items: [...keep, ...page.data], total: page.total, failed: false }),
      () => setMore({ key, items: keep, total, failed: true }),
    )
  }
  const unread = first.error != null && first.data === undefined
  return {
    items: unread ? [] : items,
    total,
    failed: unread || (added?.failed ?? false),
    retry: unread ? first.reload : next,
    more: items && !added?.failed && items.length < total ? next : undefined,
  }
}
