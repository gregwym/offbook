import { apiClient, type ApiItem } from './client'
import type {
  CreateInviteResult,
  Household,
  HouseholdDetail,
  HouseholdMember,
  HouseholdRole,
} from '../types/household'

export async function getHousehold(): Promise<HouseholdDetail> {
  const res = await apiClient.get<ApiItem<HouseholdDetail>>('/household')
  return res.data.data
}

export async function createHousehold(name: string): Promise<Household> {
  const res = await apiClient.post<ApiItem<Household>>('/household', { name })
  return res.data.data
}

export async function renameHousehold(name: string): Promise<Household> {
  const res = await apiClient.patch<ApiItem<Household>>('/household', { name })
  return res.data.data
}

export async function createInvite(role: HouseholdRole): Promise<CreateInviteResult> {
  const res = await apiClient.post<ApiItem<CreateInviteResult>>('/household/invites', { role })
  return res.data.data
}

export async function acceptInvite(token: string): Promise<unknown> {
  const res = await apiClient.post<ApiItem<unknown>>(`/invites/${encodeURIComponent(token)}/accept`)
  return res.data.data
}

// Ends the household for every member. Nobody's accounts or entries change.
export async function deleteHousehold(): Promise<void> {
  await apiClient.delete('/household')
}

export async function leaveHousehold(): Promise<void> {
  await apiClient.delete('/household/members/me')
}

export async function updateMemberRole(userID: number, role: HouseholdRole): Promise<HouseholdMember> {
  const res = await apiClient.patch<ApiItem<HouseholdMember>>(`/household/members/${userID}`, { role })
  return res.data.data
}

export async function removeMember(userID: number): Promise<void> {
  await apiClient.delete(`/household/members/${userID}`)
}

export async function transferOwner(userID: number): Promise<void> {
  await apiClient.post('/household/transfer-owner', { user_id: userID })
}
