import { apiClient, type ApiItem, type ApiList } from './client'
import type { PlaidSource, PlaidSourceDetail } from '../types/plaidSource'

export async function listPlaidSources(accountID: number, params: {
  transaction_id?: number
  from?: string
  to?: string
  unbooked?: boolean
  offset: number
  limit: number
}, signal: AbortSignal): Promise<ApiList<PlaidSource>> {
  const res = await apiClient.get<ApiList<PlaidSource>>(`/accounts/${accountID}/plaid-sources`, { params, signal })
  return res.data
}

export async function getPlaidSource(accountID: number, sourceID: number, signal: AbortSignal): Promise<PlaidSourceDetail> {
  const res = await apiClient.get<ApiItem<PlaidSourceDetail>>(`/accounts/${accountID}/plaid-sources/${sourceID}`, { signal })
  return res.data.data
}
