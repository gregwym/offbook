import { apiClient, type ApiItem } from './client'
import type { UpdateUserSettingsInput, UserSettingsView } from '../types/userSettings'

export async function getUserSettings(): Promise<UserSettingsView> {
  const res = await apiClient.get<ApiItem<UserSettingsView>>('/me/settings')
  return res.data.data
}

export async function updateUserSettings(input: UpdateUserSettingsInput): Promise<UserSettingsView> {
  const res = await apiClient.patch<ApiItem<UserSettingsView>>('/me/settings', input)
  return res.data.data
}

// Models the saved provider reports for the saved token (#954). Throws when
// the provider has no list or cannot be reached; the page then keeps the
// free-text field.
export async function listModels(): Promise<string[]> {
  const res = await apiClient.get<ApiItem<{ models: string[] }>>('/me/settings/models')
  return res.data.data.models
}
