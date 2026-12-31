import { apiClient, type ApiItem, type ApiList } from './client'

// Visibility values mirror backend model.VisibilityPrivate etc. 'private'
// is the API-only sentinel for "clear the row" — never stored.
export type AccountShareVisibility = 'private' | 'reports_only' | 'full_read'

export type AccountShare = {
  id: number
  account_id: number
  household_id: number
  visibility: AccountShareVisibility
  created_at: string
  updated_at: string
}

export async function listAccountShares(accountID: number): Promise<AccountShare[]> {
  const res = await apiClient.get<ApiList<AccountShare>>(`/accounts/${accountID}/shares`)
  return res.data.data
}

// AccountVisibilityRow is one of my own accounts with the level my household
// sees of it. 'private' means there is no share row.
export type AccountVisibilityRow = {
  account_id: number
  name: string
  account_type: string
  currency: string
  visibility: AccountShareVisibility
}

// listHouseholdAccountShares lists all my accounts and their levels in one
// read, for the household settings table.
export async function listHouseholdAccountShares(): Promise<AccountVisibilityRow[]> {
  const res = await apiClient.get<ApiList<AccountVisibilityRow>>('/household/account-shares')
  return res.data.data
}

// setAccountShare returns null when visibility === 'private' (server clears
// the row + responds 204). Otherwise the new share row. householdID is the
// household the page shows; the server refuses it after a change of household.
export async function setAccountShare(
  accountID: number,
  householdID: number,
  visibility: AccountShareVisibility,
): Promise<AccountShare | null> {
  const res = await apiClient.put<ApiItem<AccountShare> | ''>(
    `/accounts/${accountID}/shares`,
    { household_id: householdID, visibility },
  )
  if (res.status === 204 || typeof res.data === 'string') return null
  return res.data.data
}
