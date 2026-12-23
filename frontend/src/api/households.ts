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
// Like leaving, it names the household the page shows, so that an old page
// cannot end another one.
export async function deleteHousehold(householdID: number): Promise<void> {
  await apiClient.delete('/household', { params: { household_id: householdID } })
}

export async function leaveHousehold(householdID: number): Promise<void> {
  await apiClient.delete('/household/members/me', { params: { household_id: householdID } })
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
