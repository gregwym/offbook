import { apiClient } from './client'
import type { Transaction } from '../types/transaction'

export type HouseholdLedgerPage = {
  data: Transaction[]
  total: number
  limit: number
  offset: number
}

// listHouseholdAccountTransactions reads one page of a fully visible shared
// account's ledger. It is read-only and carries every kind of entry.
export async function listHouseholdAccountTransactions(
  accountID: number,
  limit: number,
  offset: number,
): Promise<HouseholdLedgerPage> {
  const res = await apiClient.get<HouseholdLedgerPage>(`/household/accounts/${accountID}/transactions`, {
    params: { limit, offset },
  })
  return res.data
}
