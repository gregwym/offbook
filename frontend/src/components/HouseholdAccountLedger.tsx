import { useEffect, useMemo, useState } from 'react'
import { listHouseholdAccountTransactions } from '../api/householdLedger'
import { useAssetsStore } from '../store/assetsStore'
import { useCategoriesStore } from '../store/categoriesStore'
import type { Account } from '../types/account'
import type { Transaction } from '../types/transaction'
import { LoadFailed } from './LoadFailed'
import { ModalShell } from './ModalShell'
import { TransactionRow } from './transactions/TransactionRow'
import { TransactionTable } from './transactions/TransactionTable'

const PAGE = 50

// HouseholdAccountLedger shows every entry of one fully visible shared
// account, read-only, newest first. It reuses the transaction table and rows;
// a household member can page through all kinds (transfers, repayments,
// trades, openings and hidden rows included) and cannot edit anything.
export function HouseholdAccountLedger({ account, onClose }: {
  account: { id: number; name: string; account_type: string; currency: string }
  onClose: () => void
}) {
  const [loaded, setLoaded] = useState<
    | { state: 'ready'; rows: Transaction[]; total: number }
    | { state: 'error' }
    | null
  >(null)
  const [attempt, setAttempt] = useState(0)
  const [loadingMore, setLoadingMore] = useState(false)
  const [moreError, setMoreError] = useState(false)
  const categories = useCategoriesStore((s) => s.categories)
  const fetchCategories = useCategoriesStore((s) => s.fetch)
  const assets = useAssetsStore((s) => s.assets)
  const fetchAssets = useAssetsStore((s) => s.fetch)

  useEffect(() => {
    void fetchCategories()
    void fetchAssets()
  }, [fetchCategories, fetchAssets])

  useEffect(() => {
    let cancelled = false
    listHouseholdAccountTransactions(account.id, PAGE, 0).then(
      (page) => { if (!cancelled) setLoaded({ state: 'ready', rows: page.data, total: page.total }) },
      () => { if (!cancelled) setLoaded({ state: 'error' }) },
    )
    return () => { cancelled = true }
  }, [account.id, attempt])

  const categoryByID = useMemo(() => new Map(categories.map((c) => [c.id, c])), [categories])
  const assetByID = useMemo(() => new Map(assets.map((a) => [a.id, a])), [assets])
  const accountForRows = useMemo(
    () => ({ id: account.id, name: account.name, account_type: account.account_type, currency: account.currency }) as unknown as Account,
    [account.id, account.name, account.account_type, account.currency],
  )
  const rows = loaded?.state === 'ready' ? loaded.rows : []
  const total = loaded?.state === 'ready' ? loaded.total : 0
  const loading = loaded === null
  const error = loaded?.state === 'error'
  const hasMore = loaded?.state === 'ready' && rows.length < total
  const retry = () => {
    setLoaded(null)
    setAttempt((n) => n + 1)
  }
  const loadMore = () => {
    if (loadingMore) return
    setLoadingMore(true)
    setMoreError(false)
    listHouseholdAccountTransactions(account.id, PAGE, rows.length).then(
      (page) => {
        setLoaded((current) => current?.state === 'ready'
          ? { state: 'ready', rows: [...current.rows, ...page.data], total: page.total } : current)
        setLoadingMore(false)
      },
      () => {
        setLoadingMore(false)
        setMoreError(true)
      },
    )
  }
  const noop = () => {}

  return (
    <ModalShell look="drawer" size="lg" title={account.name} sub={`Shared fully visible · Read-only${total > 0 ? ` · ${total} ${total === 1 ? 'transaction' : 'transactions'}` : ''}`} onClose={onClose} dismissable>
      <p className="border-b border-line px-4 py-2.5 text-xs text-sub md:px-6">
        Every entry in this account, including transfers, repayments, trades and opening balances.
      </p>
      <div className="sheet-body">
        {error ? (
          <LoadFailed what="this account’s transactions" retry={retry} />
        ) : loading ? (
          <div className="empty" role="status">Loading…</div>
        ) : rows.length === 0 ? (
          <div className="empty">No transactions in this account.</div>
        ) : (
          <TransactionTable showAccount={false} selecting={false} allSelected={false} selectedCount={0} selectableCount={0} readOnly>
            {rows.map((tx) => (
              <TransactionRow
                key={tx.id}
                tx={tx}
                account={accountForRows}
                showAccount={false}
                selecting={false}
                asset={assetByID.get(tx.asset_id)}
                categories={categories}
                category={categoryByID.get(tx.category_id ?? 0)}
                selected={false}
                onSelect={noop}
                onCategoryChange={noop}
                onSplit={noop}
                onTagClick={noop}
                onOpen={noop}
                readOnly
              />
            ))}
          </TransactionTable>
        )}
        {!loading && !error && hasMore && (
          <div className="mt-3 flex justify-center">
            <button type="button" className="btn" disabled={loadingMore} onClick={loadMore}>
              {loadingMore ? 'Loading…' : 'Load more'}
            </button>
          </div>
        )}
        {moreError && (
          <div role="alert" className="note note-error mt-2">
            Couldn’t load more transactions. <button type="button" className="font-medium underline" onClick={loadMore}>Retry</button>
          </div>
        )}
      </div>
      <div className="sheet-foot">
        <div className="flex w-full items-center justify-between gap-3">
          <div className="text-xs text-sub">Read-only · Household members cannot change this account or its entries.</div>
          <button type="button" className="btn btn-primary" onClick={onClose}>Done</button>
        </div>
      </div>
    </ModalShell>
  )
}
