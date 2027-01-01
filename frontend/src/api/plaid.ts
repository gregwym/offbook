import { isAxiosError } from 'axios'
import { apiClient, type ApiError, type ApiItem, type ApiList } from './client'
import type {
  ExchangeResponse,
  LinkTokenResponse,
  PlaidItem,
  PlaidRelinkReview,
  PlaidRelinkSelection,
  PlaidSyncError,
} from '../types/plaid'

export async function createLinkToken(
  request: { product: 'transactions' | 'investments' } | { plaid_item_id: string },
): Promise<LinkTokenResponse> {
  const res = await apiClient.post<ApiItem<LinkTokenResponse>>('/plaid/link/token', request)
  return res.data.data
}

// exchangePublicToken hands Plaid's public_token to the backend so it can
// trade for a durable access_token (encrypted server-side). The public_token
// must never be logged or persisted client-side.
export async function exchangePublicToken(publicToken: string): Promise<ExchangeResponse> {
  const res = await apiClient.post<ApiItem<ExchangeResponse>>('/plaid/link/exchange', {
    public_token: publicToken,
  })
  return res.data.data
}

export async function syncItem(itemID: string): Promise<void> {
  await apiClient.post(`/plaid/items/${encodeURIComponent(itemID)}/sync`)
}

// LINKED_KEY is the place of listItems in the read cache (lib/readCache.ts).
export const LINKED_KEY = 'personal/plaid/items'

export async function listItems(): Promise<{ items: PlaidItem[]; total: number }> {
  const res = await apiClient.get<ApiList<PlaidItem>>('/plaid/items')
  return { items: res.data.data, total: res.data.total }
}

export async function updateItemPreferences(
  itemID: string,
  preferences: { sync_paused?: boolean; reauth_reminder_days?: number },
): Promise<PlaidItem> {
  const res = await apiClient.patch<ApiItem<PlaidItem>>(`/plaid/items/${encodeURIComponent(itemID)}/preferences`, preferences)
  return res.data.data
}

export async function disconnectItem(itemID: string): Promise<void> {
  await apiClient.delete(`/plaid/items/${encodeURIComponent(itemID)}`)
}

// listSyncErrors returns DLQ rows for one Plaid item. Default
// `status=unresolved` matches the badge-driven flow; pass 'all' for an
// audit view.
export async function listSyncErrors(
  itemID: string,
  status: 'unresolved' | 'all' = 'unresolved',
): Promise<{ errors: PlaidSyncError[]; total: number }> {
  const res = await apiClient.get<ApiList<PlaidSyncError>>(
    `/plaid/items/${encodeURIComponent(itemID)}/errors`,
    { params: { status } },
  )
  return { errors: res.data.data, total: res.data.total }
}

export async function retrySyncError(errorID: number): Promise<void> {
  await apiClient.post(`/plaid/errors/${errorID}/retry`)
}

export async function dismissSyncError(errorID: number): Promise<void> {
  await apiClient.post(`/plaid/errors/${errorID}/dismiss`)
}

export function needsPlaidRelinkReview(err: unknown): boolean {
  return isAxiosError<ApiError>(err) && err.response?.data.code === 'PLAID_RELINK_REVIEW'
}

export async function getRelinkReview(itemID: string): Promise<PlaidRelinkReview | null> {
  const res = await apiClient.get<ApiItem<PlaidRelinkReview | null>>(
    `/plaid/items/${encodeURIComponent(itemID)}/relink`,
  )
  return res.data.data
}

export async function confirmRelink(itemID: string, decision: PlaidRelinkSelection): Promise<void> {
  await apiClient.post(`/plaid/items/${encodeURIComponent(itemID)}/relink`, decision)
}
