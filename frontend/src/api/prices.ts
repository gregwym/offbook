import { apiClient, type ApiItem } from './client'

// RefreshResult mirrors backend prices.RefreshResult (ADR-0014 Phase 1).
// `skipped` lists held symbols no provider could quote — those assets keep
// their last known price.
export type PriceRefreshResult = {
  refreshed: number
  historical: number
  history_incomplete: boolean
  skipped: string[]
  as_of: string
}

// refreshPrices is user-initiated by design: the click is the egress
// consent. History requests use public pairs and calendar windows.
export async function refreshPrices(): Promise<PriceRefreshResult> {
  const res = await apiClient.post<ApiItem<PriceRefreshResult>>('/prices/refresh')
  return res.data.data
}
