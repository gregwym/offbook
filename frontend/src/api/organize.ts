import { apiClient, type ApiItem } from './client'
import type { CategorySuggestion, OrganizeApplied, OrganizeDecision, OrganizeEstimate, OrganizeRun, OrganizeView } from '../types/organize'

export async function getOrganize(): Promise<OrganizeView> {
  const res = await apiClient.get<ApiItem<OrganizeView>>('/organize')
  return res.data.data
}

// The size of asking the model again about everything. Never calls the model.
export async function estimateOrganizeRun(): Promise<OrganizeEstimate> {
  const res = await apiClient.post<ApiItem<OrganizeEstimate>>('/organize/estimate')
  return res.data.data
}

export async function getOrganizeRun(): Promise<OrganizeRun | null> {
  const res = await apiClient.get<ApiItem<OrganizeRun | null>>('/organize/run')
  return res.data.data
}

// Asks the model about what it has not answered, or about everything again.
// It runs on the server and continues without this page.
export async function startOrganizeRun(everything: boolean): Promise<OrganizeRun | null> {
  const res = await apiClient.post<ApiItem<OrganizeRun | null>>('/organize/run', { everything })
  return res.data.data
}

export async function pauseOrganizeRun(): Promise<OrganizeRun | null> {
  const res = await apiClient.post<ApiItem<OrganizeRun | null>>('/organize/run/pause')
  return res.data.data
}

export async function discardOrganizeRun(): Promise<void> {
  await apiClient.delete('/organize/run')
}

// Says no to a suggested change to a category. It is not suggested again.
export async function dismissSuggestion(s: CategorySuggestion): Promise<void> {
  await apiClient.post('/organize/suggestions/dismiss', { action: s.action, category_id: s.category_id })
}

export async function applyOrganize(decisions: OrganizeDecision[]): Promise<OrganizeApplied> {
  const res = await apiClient.post<ApiItem<OrganizeApplied>>('/organize/apply', { decisions })
  return res.data.data
}
