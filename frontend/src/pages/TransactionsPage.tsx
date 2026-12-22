import { useCallback, useEffect, useMemo, useState } from 'react'
import { Plus, Upload } from 'lucide-react'
import { useStore } from 'zustand'
import { listTransactionTags } from '../api/transactions'
import { DeleteTransactionDialog } from '../components/DeleteTransactionDialog'
import { EditDetailsModal } from '../components/EditDetailsModal'
import { ImportTransactionsModal } from '../components/ImportTransactionsModal'
import { NewCategoryDialog } from '../components/NewCategoryDialog'
import { OrganizeTransactions } from '../components/organize/OrganizeTransactions'
import { Pagination } from '../components/Pagination'
import { RuleFormModal } from '../components/RuleFormModal'
import { SplitTransactionModal } from '../components/SplitTransactionModal'
import { TagEditorModal } from '../components/TagEditorModal'
import { AccountHeader } from '../components/transactions/AccountHeader'
import { AddTransactionModal } from '../components/transactions/AddTransactionModal'
import { BulkActionsBar } from '../components/transactions/BulkActionsBar'
import { EmptyTransactions } from '../components/transactions/EmptyTransactions'
import { PairedTradeRow } from '../components/transactions/PairedTradeRow'
import { PlaidSourcesModal } from '../components/transactions/PlaidSourcesModal'
import { ReviewBanner } from '../components/transactions/ReviewBanner'
import { RuleCreatedToast } from '../components/transactions/RuleCreatedToast'
import { SpendingBanner } from '../components/transactions/SpendingBanner'
import { Toast } from '../components/transactions/Toast'
import { TransactionFilterBar } from '../components/transactions/TransactionFilterBar'
import { TransactionRow } from '../components/transactions/TransactionRow'
import { TransactionTable } from '../components/transactions/TransactionTable'
import { UpdateBalanceModal } from '../components/UpdateBalanceModal'
import { useKnownAssets } from '../hooks/useKnownAssets'
import { useTransactionActions } from '../hooks/useTransactionActions'
import { useTransactionFilters } from '../hooks/useTransactionFilters'
import { canUpdateBalance, isBrokerage } from '../lib/accountActions'
import { reviewGroups } from '../lib/reviewGroups'
import { excludedAsTransfer, mapByID, tradePartners } from '../lib/transactionRows'
import { useAccountsStore } from '../store/accountsStore'
import { useAuthStore } from '../store/authStore'
import { useCategoriesStore } from '../store/categoriesStore'
import { useRulesStore } from '../store/rulesStore'
import { createTransactionsStore, useTransactionsStore } from '../store/transactionsStore'
import type { Account } from '../types/account'
import type { CreateRuleInput } from '../types/categorizationRule'
import type { Category } from '../types/category'
import type { TagCount, Transaction } from '../types/transaction'

type Scope = { account: Account; assetId?: number; refreshAccount: () => void }

// One dialog is open at a time.
type Dialog =
  | { kind: 'add' | 'import' | 'sources' }
  | { kind: 'balance'; account: Account }
  | { kind: 'split' | 'tags' | 'delete' | 'details' | 'rule'; tx: Transaction }
  | { kind: 'category'; name: string; apply: (category: Category) => void }

// TransactionsPage lists every transaction, or those of one account or asset
// when `scope` is set.
export function TransactionsPage({ scope }: { scope?: Scope }) {
  const [store] = useState(() => scope
    ? createTransactionsStore({
        account_id: scope.account.id,
        asset_id: scope.assetId,
        group_trades: scope.assetId === undefined && isBrokerage(scope.account),
      })
    : useTransactionsStore)
  const {
    transactions, total, spendTotal, loading, error, filter, page, pageSize, reviewPending,
    fetch, setFilter, setPage, create, setCategory, update, remove,
  } = useStore(store)
  const { accounts: allAccounts, fetch: fetchAccounts } = useAccountsStore()
  const scopedAccount = scope?.account
  const accounts = useMemo(() => scopedAccount ? [scopedAccount] : allAccounts, [allAccounts, scopedAccount])
  const { categories, fetch: fetchCategories } = useCategoriesStore()
  const { rules, fetch: fetchRules, create: createRule } = useRulesStore()
  const canManageCategories = useAuthStore((s) => s.user?.is_admin === true)
  const [tags, setTags] = useState<TagCount[]>([])
  const refreshTags = useCallback(() => {
    void listTransactionTags().then(setTags).catch(() => { /* the tag filter stays empty */ })
  }, [])
  useEffect(() => {
    refreshTags()
    if (!scopedAccount) void fetchAccounts()
    void fetchCategories()
    void fetchRules()
  }, [fetchAccounts, fetchCategories, fetchRules, refreshTags, scopedAccount])

  const filters = useTransactionFilters({ scoped: scope !== undefined, accounts, categories, remembered: filter, apply: setFilter })
  const { focusID, needsReview } = filters
  const syncedAt = useMemo(() => accounts.map((a) => a.last_synced_at ?? '').sort().at(-1) || null, [accounts])
  const actions = useTransactionActions(store, needsReview, syncedAt)
  const { reviewCount, refreshCount } = actions
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [newRule, setNewRule] = useState<string | null>(null)
  const close = useCallback(() => setDialog(null), [])

  useEffect(() => {
    if (focusID == null || loading || !transactions.some((t) => t.id === focusID)) return
    document.getElementById(`transaction-${focusID}`)?.scrollIntoView?.({ block: 'center' })
  }, [focusID, loading, transactions])

  const accountByID = useMemo(() => mapByID(accounts), [accounts])
  const categoryByID = useMemo(() => mapByID(categories), [categories])
  const assetByID = useKnownAssets(transactions)
  const partners = useMemo(() => tradePartners(transactions), [transactions])
  // Only rows on screen can be selected.
  const selectable = transactions.filter((t) => t.kind === 'flow' || t.kind === undefined)
  const selectedRows = selectable.filter((t) => actions.selected.has(t.id))
  const allSelected = selectable.length > 0 && selectedRows.length === selectable.length

  const reload = () => { void fetch() }
  const reloadWithAccount = () => {
    scope?.refreshAccount()
    void fetch()
  }
  const currencyOf = (tx: Transaction) => assetByID.get(tx.asset_id)?.symbol ?? accountByID.get(tx.account_id)?.currency ?? 'USD'
  const isTransfer = (tx: Transaction) => excludedAsTransfer(tx, categoryByID.get(tx.category_id ?? 0))
  const newCategory = canManageCategories
    ? (name: string, apply: (category: Category) => void) => setDialog({ kind: 'category', name, apply })
    : undefined
  const pages = Math.max(1, Math.ceil(total / pageSize))
  const showAccount = !scope && !filters.accountID

  const renderRow = (t: Transaction) => {
    const account = accountByID.get(t.account_id)
    const partner = partners.get(t.id)
    if (partner) {
      // The pair is shown once, where its newer side is.
      if (partner.id > t.id && partners.has(partner.id)) return null
      return (
        <PairedTradeRow
          key={t.id}
          legA={t}
          legB={partner}
          account={account}
          showAccount={showAccount}
          assetByID={assetByID}
          categories={categories}
          categoryByID={categoryByID}
          onCategoryChange={(id, categoryID) => {
            // The store shows a failure. A partner from another page is not in
            // the store, so load the list again to show its change.
            void setCategory(id, categoryID).then(() => { if (t.trade_partner) reload() }, () => {})
          }}
          onCreateRule={(tx) => setDialog({ kind: 'rule', tx })}
          onEditDetails={(tx) => setDialog({ kind: 'details', tx })}
          onDelete={(tx) => setDialog({ kind: 'delete', tx })}
        />
      )
    }
    return (
      <TransactionRow
        key={t.id}
        tx={t}
        account={account}
        showAccount={showAccount}
        asset={assetByID.get(t.asset_id)}
        categories={categories}
        currentCategory={categoryByID.get(t.category_id ?? 0)}
        selected={actions.selected.has(t.id)}
        focused={focusID === t.id}
        onSelect={() => actions.toggle(t.id)}
        onToggleReviewed={() => void actions.review([t.id], t.reviewed_at == null)}
        onCategoryChange={(categoryID) => { void setCategory(t.id, categoryID) }}
        onNewCategory={newCategory && ((name) => newCategory(name, (c) => { void setCategory(t.id, c.id) }))}
        onToggleHidden={() => { void update(t.id, { hidden: t.hidden_at == null }) }}
        onTagClick={filters.setTag}
        onCreateRule={() => setDialog({ kind: 'rule', tx: t })}
        onSplit={() => setDialog({ kind: 'split', tx: t })}
        onEditTags={() => setDialog({ kind: 'tags', tx: t })}
        onEditDetails={() => setDialog({ kind: 'details', tx: t })}
        onDelete={() => setDialog({ kind: 'delete', tx: t })}
      />
    )
  }

  return (
    <div>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          {scope
            ? <h2 className="font-semibold text-gray-900">Transactions</h2>
            : <h1 className="text-2xl font-semibold text-gray-900">Transactions</h1>}
          <p className="mt-1 text-sm text-gray-500">{total} {needsReview ? 'to review' : 'total'}</p>
        </div>
        {scope?.assetId === undefined && (
          <div className="flex flex-wrap items-center gap-2">
            {!scope && (
              <OrganizeTransactions
                accountName={(id) => accountByID.get(id)?.name}
                onChange={() => {
                  useCategoriesStore.setState({ loaded: false })
                  void fetchCategories()
                  actions.select([])
                  actions.dismiss()
                  reload()
                  void refreshCount()
                  refreshTags()
                }}
              />
            )}
            {scopedAccount?.plaid_item_id && (
              <button type="button" onClick={() => setDialog({ kind: 'sources' })} className="min-h-10 px-2 text-sm font-medium text-indigo-700 hover:underline">
                Plaid sources
              </button>
            )}
            <button
              type="button"
              onClick={() => setDialog({ kind: 'import' })}
              className="inline-flex items-center gap-2 rounded-md border border-gray-300 bg-surface px-3 py-2 text-sm font-medium text-gray-700 hover:bg-gray-50"
            >
              <Upload size={16} /> Import
            </button>
            <button
              type="button"
              onClick={() => setDialog({ kind: 'add' })}
              className="inline-flex items-center gap-2 whitespace-nowrap rounded-md bg-indigo-600 px-3 py-2 text-sm font-medium text-white hover:bg-indigo-700"
            >
              <Plus size={16} /> Add transaction
            </button>
            {scopedAccount && canUpdateBalance(scopedAccount) && (
              <button type="button" onClick={() => setDialog({ kind: 'balance', account: scopedAccount })} className="min-h-10 text-sm font-medium text-indigo-700">
                Update balance
              </button>
            )}
          </div>
        )}
      </div>

      {filters.account && (
        <AccountHeader
          account={filters.account}
          onUpdateBalance={() => { if (filters.account) setDialog({ kind: 'balance', account: filters.account }) }}
          onShowAll={() => filters.setAccountID('')}
        />
      )}
      {error && (
        <div role="alert" className="mt-4 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          {error}{scope && <> <button type="button" className="min-h-10 font-medium underline" onClick={reload}>Try again</button></>}
        </div>
      )}
      {filters.spending && <SpendingBanner filters={filters} total={total} spendTotal={spendTotal} />}
      {syncedAt && !needsReview && reviewCount != null && reviewCount > 0 && (
        <ReviewBanner key={syncedAt} syncedAt={syncedAt} count={reviewCount} onShow={() => filters.setNeedsReview(true)} />
      )}
      {focusID != null && (
        <div className="mt-4 flex flex-wrap items-center gap-2 rounded-md border border-indigo-200 bg-indigo-50 px-3 py-2 text-sm text-indigo-900">
          <span>Showing transaction #{focusID}.</span>
          <button type="button" onClick={filters.clearFocus} className="font-medium underline hover:text-indigo-700">Show all transactions</button>
        </div>
      )}

      <TransactionFilterBar filters={filters} scoped={scope !== undefined} accounts={accounts} categories={categories} tags={tags} reviewCount={reviewCount} />

      {needsReview && <MerchantGroups rows={transactions} accountByID={accountByID} disabled={actions.busy} onSelect={actions.select} />}
      {selectedRows.length > 0 && (
        <BulkActionsBar
          rows={selectedRows}
          actions={actions}
          needsReview={needsReview}
          categories={categories}
          categoryByID={categoryByID}
          onNewCategory={newCategory}
        />
      )}

      <TransactionTable
        showAccount={showAccount}
        allSelected={allSelected}
        onSelectAll={selectable.length > 0 ? () => actions.select(allSelected ? [] : selectable.map((t) => t.id)) : undefined}
      >
        {transactions.map(renderRow)}
        {transactions.length === 0 && loading && (
          <tr><td colSpan={8} className="px-4 py-6 text-center text-gray-400">Loading…</td></tr>
        )}
        {transactions.length === 0 && !loading && !(error && total === 0) && (
          <tr>
            <td colSpan={8} className="px-4 py-10 text-center text-gray-500">
              <EmptyTransactions
                filters={filters}
                total={total}
                saving={reviewPending > 0}
                scope={scope && (scope.assetId === undefined ? 'account' : 'asset')}
                hasAccounts={accounts.length > 0}
                onShowPage={() => setPage(Math.min(page, pages - 1))}
              />
            </td>
          </tr>
        )}
      </TransactionTable>
      <Pagination page={page} pages={pages} onPage={setPage} loading={loading} />

      {dialog?.kind === 'add' && (
        <AddTransactionModal
          accounts={accounts}
          categories={categories}
          onClose={close}
          onSubmit={async (input) => {
            await create(input)
            close()
            scope?.refreshAccount()
          }}
        />
      )}
      {dialog?.kind === 'import' && (
        <ImportTransactionsModal
          accounts={accounts}
          initialAccountID={filters.account?.id}
          onClose={close}
          onImported={reloadWithAccount}
          onUndone={reloadWithAccount}
        />
      )}
      {dialog?.kind === 'balance' && (
        <UpdateBalanceModal
          account={dialog.account}
          onClose={close}
          onUpdated={() => {
            if (!scope) void fetchAccounts()
            reloadWithAccount()
          }}
        />
      )}
      {dialog?.kind === 'split' && (
        <SplitTransactionModal tx={dialog.tx} currency={currencyOf(dialog.tx)} categories={categories} onClose={close} onSaved={reload} />
      )}
      {dialog?.kind === 'tags' && (
        <TagEditorModal tx={dialog.tx} suggestions={tags} onClose={close} onSaved={() => { refreshTags(); reload() }} />
      )}
      {dialog?.kind === 'details' && (
        <EditDetailsModal tx={dialog.tx} currency={currencyOf(dialog.tx)} onClose={close} onSaved={reload} />
      )}
      {dialog?.kind === 'delete' && (
        <DeleteTransactionDialog
          tx={dialog.tx}
          canHide={dialog.tx.kind === 'flow' && dialog.tx.hidden_at == null && !isTransfer(dialog.tx)}
          onClose={close}
          onDelete={async () => {
            await remove(dialog.tx.id)
            reloadWithAccount()
            void refreshCount()
          }}
          onHide={async () => { await update(dialog.tx.id, { hidden: true }) }}
        />
      )}
      {dialog?.kind === 'rule' && (
        <RuleFormModal
          mode="create"
          categories={categories}
          defaults={{
            pattern: [dialog.tx.merchant_name, dialog.tx.description_clean, dialog.tx.description].map((s) => s?.trim()).find(Boolean) ?? '',
            match_type: 'contains',
            category_id: dialog.tx.category_id ?? undefined,
            // A new rule comes before the existing ones.
            priority: Math.max(0, ...rules.map((r) => r.priority)) + 10,
          }}
          onClose={close}
          onSubmit={async (input) => {
            const { pattern } = input as CreateRuleInput
            await createRule(input as CreateRuleInput)
            close()
            setNewRule(pattern)
          }}
        />
      )}
      {dialog?.kind === 'category' && (
        <NewCategoryDialog initialName={dialog.name} onCreated={(c) => { close(); dialog.apply(c) }} onCancel={close} />
      )}
      {dialog?.kind === 'sources' && scopedAccount && <PlaidSourcesModal accountID={scopedAccount.id} onClose={close} />}

      {actions.outcome && (
        <Toast
          message={actions.outcome.message}
          busy={actions.busy}
          onUndo={actions.outcome.undo && (() => void actions.outcome?.undo?.())}
          onDismiss={actions.dismiss}
        />
      )}
      {newRule !== null && <RuleCreatedToast key={newRule} pattern={newRule} onApplied={reload} onDismiss={() => setNewRule(null)} />}
    </div>
  )
}

// MerchantGroups selects every row of one merchant in the review inbox.
function MerchantGroups({ rows, accountByID, disabled, onSelect }: {
  rows: Transaction[]
  accountByID: Map<number, Account>
  disabled: boolean
  onSelect: (ids: number[]) => void
}) {
  const groups = reviewGroups(rows)
  if (groups.length === 0) return null
  return (
    <div className="mt-3 flex flex-wrap items-center gap-2 text-sm text-gray-600">
      Select a merchant on this page
      {groups.map(({ merchant, row, ids }) => (
        <button key={row.id} type="button" disabled={disabled} className="min-h-9 rounded-md border px-2 text-indigo-700" onClick={() => onSelect(ids)}>
          {merchant} · {accountByID.get(row.account_id)?.name} · {row.amount.startsWith('-') ? 'out' : 'in'} · {ids.length}
        </button>
      ))}
    </div>
  )
}
