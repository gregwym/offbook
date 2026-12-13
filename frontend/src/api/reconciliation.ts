import { apiClient, type ApiItem } from './client'
import type { ReconciliationCheckpoint, ReconciliationReport, RelatedEntry } from '../types/reconciliation'
import type { Transaction } from '../types/transaction'

export async function getReconciliation(accountId: number): Promise<ReconciliationReport> {
  const res = await apiClient.get<ApiItem<ReconciliationReport>>(`/accounts/${accountId}/reconciliation`)
  return res.data.data
}

export async function acknowledgeAdjustment(transactionId: number, note?: string): Promise<Transaction> {
  const res = await apiClient.patch<ApiItem<Transaction>>(`/transactions/${transactionId}/acknowledge`, { note })
  return res.data.data
}

export type StatementPreview = {
  opening: string
  ledger: string
  difference: string
  current: string
  closing_day: RelatedEntry[]
  version: string
}

export async function cardStatement(accountId: number, input: {
  day: string
  balance: string
  excluded: number[]
  action?: string
  version?: string
  confirmed?: boolean
}) {
  const res = await apiClient.post<ApiItem<StatementPreview>>(`/accounts/${accountId}/reconciliation/statement`, input)
  return res.data.data
}

export async function confirmDifference(accountId: number, cp: ReconciliationCheckpoint) {
  const { observation_id, asset_id, difference, current } = cp
  await apiClient.post(`/accounts/${accountId}/reconciliation/adjustment`, {
    observation_id, asset_id, difference, current,
  })
}
