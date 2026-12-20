import { apiClient } from './client'

export async function unlinkTransfer(transactionID: number): Promise<void> {
  await apiClient.post(`/transactions/${transactionID}/unlink-transfer`)
}
