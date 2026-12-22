import { useEffect, useMemo, useRef } from 'react'
import { mapByID } from '../lib/transactionRows'
import { useAssetsStore } from '../store/assetsStore'
import type { Transaction } from '../types/transaction'

// useKnownAssets returns the asset catalog by ID. A sync can add securities
// after this session loaded it, so rows that name an unknown asset refresh it,
// once for each set of rows: an asset that stays missing is not asked for in a
// loop.
export function useKnownAssets(transactions: Transaction[]) {
  const { assets, loaded, fetch, refresh } = useAssetsStore()
  useEffect(() => { void fetch() }, [fetch])
  const byID = useMemo(() => mapByID(assets), [assets])
  const asked = useRef<Transaction[] | null>(null)
  useEffect(() => {
    if (!loaded || asked.current === transactions) return
    const unknown = (id?: number) => id != null && id > 0 && !byID.has(id)
    if (!transactions.some((t) => unknown(t.asset_id) || unknown(t.trade_partner?.asset_id))) return
    asked.current = transactions
    void refresh()
  }, [loaded, byID, transactions, refresh])
  return byID
}
