import { apiClient, type ApiItem, type ApiList } from './client'
import type {
  ExchangeResponse,
  LinkTokenResponse,
  PlaidInstitution,
  PlaidItem,
  PlaidSyncError,
} from '../types/plaid'

export async function searchInstitutions(query: string): Promise<PlaidInstitution[]> {
  const res = await apiClient.post<ApiItem<PlaidInstitution[]>>('/plaid/institutions/search', { query })
  return res.data.data
}

export async function createLinkToken(
  request: { institution_id: string } | { plaid_item_id: string; add_card_transactions?: true },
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

export async function syncItem(itemID: string, requireCardTransactions = false): Promise<void> {
  await apiClient.post(`/plaid/items/${encodeURIComponent(itemID)}/sync`, undefined, {
    params: requireCardTransactions ? { require_card_transactions: true } : undefined,
  })
}

export async function listItems(): Promise<{ items: PlaidItem[]; total: number }> {
  const res = await apiClient.get<ApiList<PlaidItem>>('/plaid/items')
  return { items: res.data.data, total: res.data.total }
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

// resetSandboxItemLogin forces plaidItemID into ITEM_LOGIN_REQUIRED via
// Plaid's sandbox-only endpoint. 404s on any non-sandbox instance — only
// used by acceptance tests to exercise the #364 reconnect flow
// deterministically, never a normal-user code path.
export async function resetSandboxItemLogin(itemID: string): Promise<void> {
  await apiClient.post(`/plaid/items/${encodeURIComponent(itemID)}/sandbox/reset-login`)
}
