import { apiClient, type ApiItem } from './client'
import type { ServerSettings, ServerSettingsInput } from '../types/serverSettings'

export async function getServerSettings(): Promise<ServerSettings> {
  const res = await apiClient.get<ApiItem<ServerSettings>>('/server/settings')
  return res.data.data
}

export async function updateServerSettings(input: ServerSettingsInput): Promise<ServerSettings> {
  const res = await apiClient.patch<ApiItem<ServerSettings>>('/server/settings', input)
  return res.data.data
}
