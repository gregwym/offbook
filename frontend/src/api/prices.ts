import { apiClient, type ApiItem } from './client'
import type { Price, SetManualPriceInput } from '../types/price'

// RefreshResult mirrors backend prices.RefreshResult (ADR-0014 Phase 1).
// `skipped` lists held symbols no provider could quote — those assets keep
// their stale/partial flags until a covering provider lands.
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

// setManualPrice is the Tier-1 manual price-entry affordance (#373) — the
// always-available pricing floor for an asset no provider or trade has
// priced yet.
export async function setManualPrice(assetID: number, input: SetManualPriceInput): Promise<Price> {
  const res = await apiClient.post<ApiItem<Price>>(`/assets/${assetID}/prices`, input)
  return res.data.data
}
