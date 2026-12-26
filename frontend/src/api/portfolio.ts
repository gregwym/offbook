import { apiClient, unwrap, type ApiItem, type ApiList } from './client'
import { inScope } from './scope'
import type { Portfolio, PortfolioActivity } from '../types/portfolio'
import type { Interval } from '../lib/period'
import type { Scope } from '../types/scope'

// The days [from, to) of one account or of all. Without `from` they start with
// the records. The steps are the ones that read well.
export type PortfolioQuery = { from?: string; to: string; account_id?: number; interval?: Interval }

export type ActivityQuery = PortfolioQuery & {
  asset_id?: number
  day?: string
  // One kind, or `income`, or `deposits` for all that counts as a net deposit.
  kind?: string
}

export const getPortfolio = (scope: Scope, query: PortfolioQuery) =>
  unwrap(apiClient.get<ApiItem<Portfolio>>('/dashboard/portfolio', inScope(scope, query)))

// Newest first.
export const getPortfolioActivity = (scope: Scope, query: ActivityQuery & { limit: number; offset: number }) =>
  apiClient.get<ApiList<PortfolioActivity>>('/dashboard/portfolio/activity', inScope(scope, query)).then((res) => res.data)
