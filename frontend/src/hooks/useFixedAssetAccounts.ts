import { useEffect, useMemo, useRef } from 'react'
import { fixedAssetAccounts } from '../lib/fixedAssets'
import { useAccountsStore } from '../store/accountsStore'
import type { Account } from '../types/account'

// useFixedAssetAccounts returns the user's added fixed asset accounts for the
// asset choice on a payment or split line. The accounts are read once if the
// page did not load them already, such as a single account's ledger.
export function useFixedAssetAccounts(): Account[] {
  const accounts = useAccountsStore((state) => state.accounts)
  const loaded = useAccountsStore((state) => state.loaded)
  const fetch = useAccountsStore((state) => state.fetch)
  const asked = useRef(false)
  useEffect(() => {
    if (loaded || asked.current) return
    asked.current = true
    void fetch()
  }, [loaded, fetch])
  return useMemo(() => fixedAssetAccounts(accounts), [accounts])
}
