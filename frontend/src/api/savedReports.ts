import { apiClient, type ApiItem, type ApiList } from './client'
import type { SavedReportChange, SavedReportInput, SavedReportRow } from '../types/userSettings'

export async function listSavedReports(): Promise<SavedReportRow[]> {
  const res = await apiClient.get<ApiList<SavedReportRow>>('/me/saved-reports')
  return res.data.data
}

export async function createSavedReport(input: SavedReportInput): Promise<SavedReportRow> {
  const res = await apiClient.post<ApiItem<SavedReportRow>>('/me/saved-reports', input)
  return res.data.data
}

export async function updateSavedReport(id: number, change: SavedReportChange): Promise<SavedReportRow> {
  const res = await apiClient.patch<ApiItem<SavedReportRow>>(`/me/saved-reports/${id}`, change)
  return res.data.data
}

export async function deleteSavedReport(id: number): Promise<void> {
  await apiClient.delete(`/me/saved-reports/${id}`)
}
