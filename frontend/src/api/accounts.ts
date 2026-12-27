import { apiClient, type ApiItem, type ApiList } from './client'
import type {
  Account,
  AccountIdentity,
  HiddenAccount,
  HoldingSource,
  CreateAccountInput,
  UpdateAccountInput,
  UpdateBalanceInput,
  UpdateBalanceResult,
} from '../types/account'

export type AccountListFilter = {
  institution_slug?: string
  account_type?: string
  limit?: number
  offset?: number
}

export async function listAccounts(f: AccountListFilter = {}): Promise<{ items: Account[]; total: number }> {
  const params: Record<string, string | number | boolean> = {}
  if (f.institution_slug) params.institution_slug = f.institution_slug
  if (f.account_type) params.account_type = f.account_type
  if (f.limit !== undefined) params.limit = f.limit
  if (f.offset !== undefined) params.offset = f.offset
  const res = await apiClient.get<ApiList<Account>>('/accounts', { params })
  return { items: res.data.data, total: res.data.total }
}

// The accounts the owner hid. No other read has them.
export async function listHiddenAccounts(): Promise<HiddenAccount[]> {
  const res = await apiClient.get<ApiList<HiddenAccount>>('/accounts', { params: { is_active: false, limit: 200 } })
  return res.data.data
}

export async function getAccount(id: number): Promise<Account> {
  const res = await apiClient.get<ApiItem<Account>>(`/accounts/${id}`)
  return res.data.data
}

export async function createAccount(input: CreateAccountInput): Promise<Account> {
  const res = await apiClient.post<ApiItem<Account>>('/accounts', input)
  return res.data.data
}

export async function updateAccount(id: number, input: UpdateAccountInput): Promise<Account> {
  const res = await apiClient.patch<ApiItem<Account>>(`/accounts/${id}`, input)
  return res.data.data
}

// Record what the bank says the balance is; the backend reconciles the ledger
// to it with an opening_balance/adjustment row (#504). Manual accounts only.
export async function updateAccountBalance(id: number, input: UpdateBalanceInput): Promise<UpdateBalanceResult> {
  const res = await apiClient.post<ApiItem<UpdateBalanceResult>>(`/accounts/${id}/balance`, input)
  return res.data.data
}

export async function deleteAccount(id: number): Promise<void> {
  await apiClient.delete(`/accounts/${id}`)
}

// Holder and full numbers are read only when the owner opens them, never with
// the account itself.
export async function getAccountIdentity(id: number): Promise<AccountIdentity> {
  const res = await apiClient.get<ApiItem<AccountIdentity>>(`/accounts/${id}/identity`)
  return res.data.data
}

export async function saveAccountIdentity(id: number, changes: Partial<AccountIdentity>): Promise<AccountIdentity> {
  const res = await apiClient.patch<ApiItem<AccountIdentity>>(`/accounts/${id}/identity`, changes)
  return res.data.data
}

export async function chooseHolding(accountId: number, source: HoldingSource, assetId: number) {
  await apiClient.put(`/accounts/${accountId}/holding-choice`, {
    id: source.id, as_of: source.as_of, previous: source.chosen_asset_id, asset_id: assetId,
  })
}
