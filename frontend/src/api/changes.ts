import { apiClient, type ApiItem, type ApiList } from './client'
import type { Run, Undone } from '../types/change'

// The last rules or Organize run and the last automatic one, newest first,
// without the ones already undone.
export async function getRuns(): Promise<Run[]> {
  const res = await apiClient.get<ApiList<Run>>('/changes/runs')
  return res.data.data
}

// Puts back what one action changed, by the receipt it returned. What changed
// since is kept.
export async function undoChange(receiptID: number): Promise<Undone> {
  const res = await apiClient.post<ApiItem<Undone>>(`/changes/${receiptID}/undo`)
  return res.data.data
}
