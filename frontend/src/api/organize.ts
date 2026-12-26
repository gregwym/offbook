import { apiClient, type ApiItem } from './client'
import type { Improvement, OrganizeApplied, OrganizeDecision, OrganizeEstimate, OrganizeRun, OrganizeView } from '../types/organize'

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

// The improvements that wait for an answer. Mostly there are none.
export async function getImprovements(): Promise<Improvement[]> {
  const res = await apiClient.get<ApiItem<Improvement[]>>('/organize/suggestions')
  return res.data.data
}

export async function applyImprovement(key: string, version: string): Promise<OrganizeApplied> {
  const res = await apiClient.post<ApiItem<OrganizeApplied>>('/organize/suggestions/apply', { key, version })
  return res.data.data
}

// Keeps it away until much more speaks for it.
export async function dismissImprovement(key: string): Promise<void> {
  await apiClient.post('/organize/suggestions/dismiss', { key })
}

export async function applyOrganize(decisions: OrganizeDecision[]): Promise<OrganizeApplied> {
  const res = await apiClient.post<ApiItem<OrganizeApplied>>('/organize/apply', { decisions })
  return res.data.data
}
