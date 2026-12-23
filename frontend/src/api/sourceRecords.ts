import { apiClient, type ApiItem, type ApiList } from './client'
import type { SourceRecord, SourceRecordDetail } from '../types/sourceRecord'

export async function listSourceRecords(accountID: number, params: {
  transaction_id?: number
  from?: string
  to?: string
  unbooked?: boolean
  offset: number
  limit: number
}, signal: AbortSignal): Promise<ApiList<SourceRecord>> {
  const res = await apiClient.get<ApiList<SourceRecord>>(`/accounts/${accountID}/source-records`, { params, signal })
  return res.data
}

export async function getSourceRecord(accountID: number, recordID: number, signal: AbortSignal): Promise<SourceRecordDetail> {
  const res = await apiClient.get<ApiItem<SourceRecordDetail>>(`/accounts/${accountID}/source-records/${recordID}`, { signal })
  return res.data.data
}
