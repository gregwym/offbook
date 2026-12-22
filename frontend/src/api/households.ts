import { apiClient, type ApiItem } from './client'
import type {
  CreateInviteResult,
  Household,
  HouseholdDetail,
  HouseholdMember,
  HouseholdRole,
} from '../types/household'

export async function getHousehold(id: number): Promise<HouseholdDetail> {
  const res = await apiClient.get<ApiItem<HouseholdDetail>>(`/households/${id}`)
  return res.data.data
}

export async function createHousehold(name: string): Promise<Household> {
  const res = await apiClient.post<ApiItem<Household>>('/households', { name })
  return res.data.data
}

export async function renameHousehold(id: number, name: string): Promise<Household> {
  const res = await apiClient.patch<ApiItem<Household>>(`/households/${id}`, { name })
  return res.data.data
}

export async function createInvite(
  householdID: number,
  role: HouseholdRole,
): Promise<CreateInviteResult> {
  const res = await apiClient.post<ApiItem<CreateInviteResult>>(
    `/households/${householdID}/invites`,
    { role },
  )
  return res.data.data
}

export async function acceptInvite(token: string): Promise<unknown> {
  const res = await apiClient.post<ApiItem<unknown>>(`/invites/${encodeURIComponent(token)}/accept`)
  return res.data.data
}

// Ends the household for every member. Nobody's accounts or entries change.
export async function deleteHousehold(id: number): Promise<void> {
  await apiClient.delete(`/households/${id}`)
}

export async function leaveHousehold(id: number): Promise<void> {
  await apiClient.delete(`/households/${id}/members/me`)
}

export async function updateMemberRole(
  householdID: number,
  userID: number,
  role: HouseholdRole,
): Promise<HouseholdMember> {
  const res = await apiClient.patch<ApiItem<HouseholdMember>>(
    `/households/${householdID}/members/${userID}`,
    { role },
  )
  return res.data.data
}

export async function removeMember(householdID: number, userID: number): Promise<void> {
  await apiClient.delete(`/households/${householdID}/members/${userID}`)
}

export async function transferOwner(householdID: number, userID: number): Promise<void> {
  await apiClient.post(`/households/${householdID}/transfer-owner`, { user_id: userID })
}
