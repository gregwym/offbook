import { apiClient, type ApiItem } from './client'
import type { OrganizeApplied, OrganizeDecision, OrganizeEstimate, OrganizeRun, OrganizeView } from '../types/organize'

export async function getOrganize(): Promise<OrganizeView> {
  const res = await apiClient.get<ApiItem<OrganizeView>>('/organize')
  return res.data.data
}

// The size of asking the model again about everything. Never calls the model.
export async function estimateOrganizeRun(prompt: string): Promise<OrganizeEstimate> {
  const res = await apiClient.post<ApiItem<OrganizeEstimate>>('/organize/estimate', { prompt })
  return res.data.data
}

export async function getOrganizeRun(): Promise<OrganizeRun | null> {
  const res = await apiClient.get<ApiItem<OrganizeRun | null>>('/organize/run')
  return res.data.data
}

// Asks the model about what it has not answered, or about everything again.
// It runs on the server and continues without this page.
export async function startOrganizeRun(input: { everything: boolean, prompt?: string }): Promise<OrganizeRun | null> {
  const res = await apiClient.post<ApiItem<OrganizeRun | null>>('/organize/run', input)
  return res.data.data
}

export async function pauseOrganizeRun(): Promise<OrganizeRun | null> {
  const res = await apiClient.post<ApiItem<OrganizeRun | null>>('/organize/run/pause')
  return res.data.data
}

export async function discardOrganizeRun(): Promise<void> {
  await apiClient.delete('/organize/run')
}

export async function applyOrganize(decisions: OrganizeDecision[]): Promise<OrganizeApplied> {
  const res = await apiClient.post<ApiItem<OrganizeApplied>>('/organize/apply', { decisions })
  return res.data.data
}
