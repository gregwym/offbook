import { useMemo } from 'react'
import { sharedAccounts } from '../lib/readCache'
import { useAuthStore } from '../store/authStore'
import type { Account, AccountType } from '../types/account'
import type { AccountBalance } from '../types/dashboard'
import { SCOPE_HOUSEHOLD } from '../types/scope'
import { useAnswer } from './useAnswer'

export type HouseholdAccount = Account & {
  owner_user_id: number
  visibility: 'reports_only' | 'full_read'
  balance_checked_on?: string
}

// accountFromBalance shapes a household account row for the components the
// personal pages already use. Only fields those components read are filled.
export function accountFromBalance(row: AccountBalance): HouseholdAccount {
  return {
    id: row.account_id,
    user_id: row.owner_user_id,
    name: row.name,
    institution_slug: '',
    account_type: row.account_type as AccountType,
    currency: row.currency,
    primary_quote_asset_id: row.primary_quote_asset_id,
    balance: row.balance,
    balance_complete: row.complete,
    prices_from: row.prices_from,
    last_four: null,
    plaid_account_id: null,
    plaid_item_id: null,
    is_active: true,
    created_at: '',
    updated_at: '',
    last_sync_status: null,
    last_synced_at: null,
    last_sync_error: null,
    last_observed_at: null,
    last_observed_source: null,
    needs_attention: false,
    owner_user_id: row.owner_user_id,
    visibility: row.visibility,
    balance_checked_on: row.balance_checked_on,
  }
}

// useHouseholdAccounts reads every shared account of the household book and
// the subset the reader may see transaction by transaction: their own shared
// accounts at either level, plus family accounts that are fully visible.
export function useHouseholdAccounts(enabled = true) {
  const userID = useAuthStore((s) => s.user?.id ?? null)
  const answer = useAnswer(enabled ? `${SCOPE_HOUSEHOLD}/household-accounts` : null, async () => sharedAccounts())
  const all = useMemo(() => (answer.data ?? []).map(accountFromBalance), [answer.data])
  const visible = useMemo(
    () => all.filter((a) => a.owner_user_id === userID || a.visibility === 'full_read'),
    [all, userID],
  )
  return { all, visible, userID, answer }
}
