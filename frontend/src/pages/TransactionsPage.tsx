import { useCallback, useEffect, useLayoutEffect, useMemo, useState } from 'react'
import { Plus, Upload } from 'lucide-react'
import { useLocation, useNavigationType } from 'react-router-dom'
import { useStore } from 'zustand'
import { showsTotalCost } from '../lib/totalCost'
import { listTransactionTags } from '../api/transactions'
import { DeleteTransactionDialog } from '../components/DeleteTransactionDialog'
import { EditDetailsModal } from '../components/EditDetailsModal'
import { BackLink } from '../components/BackLink'
import { ImportTransactionsModal } from '../components/ImportTransactionsModal'
import { LoadFailed } from '../components/LoadFailed'
import { NewCategoryDialog } from '../components/NewCategoryDialog'
import { OrganizeTransactions } from '../components/organize/OrganizeTransactions'
import { PageHeader } from '../components/PageHeader'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { Pagination } from '../components/Pagination'
import { RuleFormModal } from '../components/RuleFormModal'
import { ScopeSwitch } from '../components/ScopeSwitch'
import { SplitTransactionModal } from '../components/SplitTransactionModal'
import { AccountHeader } from '../components/transactions/AccountHeader'
import { AddTransactionModal } from '../components/transactions/AddTransactionModal'
import { BulkActionsBar } from '../components/transactions/BulkActionsBar'
import { EmptyTransactions } from '../components/transactions/EmptyTransactions'
import { PairedTradeRow } from '../components/transactions/PairedTradeRow'
import { SourceRecordsModal } from '../components/transactions/SourceRecordsModal'
import { RuleCreatedToast } from '../components/transactions/RuleCreatedToast'
import { SpendingBanner } from '../components/transactions/SpendingBanner'
import { Toast } from '../components/transactions/Toast'
import { TradeDrawer } from '../components/transactions/TradeDrawer'
import { TransactionDrawer } from '../components/transactions/TransactionDrawer'
import { TransactionFilterBar } from '../components/transactions/TransactionFilterBar'
import { TransactionRow } from '../components/transactions/TransactionRow'
import { TransactionTable } from '../components/transactions/TransactionTable'
import { UpdateBalanceModal } from '../components/UpdateBalanceModal'
import { StaleNote } from '../components/StaleNote'
import { useLastAnswer, useOnReturn } from '../hooks/useAnswer'
import { answerTo, refresh } from '../lib/readCache'
import { useHouseholdAccounts } from '../hooks/useHouseholdAccounts'
import { useKnownAssets } from '../hooks/useKnownAssets'
import { useTransactionActions } from '../hooks/useTransactionActions'
import { useTransactionFilters } from '../hooks/useTransactionFilters'
import { isBrokerage } from '../lib/accountActions'
import { isBackToTab } from '../lib/keptScroll'
import { useBook } from '../hooks/useBook'
import { useOrigin } from '../lib/origin'
import { mapByID, tradePartners, tradeSides, transactionCount, uncounted } from '../lib/transactionRows'
import { txDisplayName } from '../lib/txName'
import { useAccountsStore } from '../store/accountsStore'
import { useAuthStore } from '../store/authStore'
import { useCategoriesStore } from '../store/categoriesStore'
import { useRulesStore } from '../store/rulesStore'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL } from '../types/scope'
import { createTransactionsStore, request, useHouseholdTransactionsStore, useTransactionsStore, visitedLists } from '../store/transactionsStore'
import type { Account } from '../types/account'
import type { CreateRuleInput } from '../types/categorizationRule'
import type { Category } from '../types/category'
import type { TagCount, Transaction } from '../types/transaction'

// `version` goes up when the account page changed something in the list.
type Scope = { account: Account; assetId?: number; version: number; refreshAccount: () => void }

// One dialog is open at a time.
type Dialog =
  | { kind: 'add' | 'import' }
  | { kind: 'balance'; account: Account }
  | { kind: 'split' | 'delete' | 'details' | 'records' | 'rule'; tx: Transaction }
  | { kind: 'category'; name: string; apply: (category: Category) => void }

// TransactionsPage lists every transaction, or those of one account or asset
// when `scope` is set. A step through the history or a link between the user's
// own list and one behind a spending figure opens the other list.
export function TransactionsPage({ scope }: { scope?: Scope }) {
  const { key, search } = useLocation()
  const type = useNavigationType()
  const { scope: routeScope } = useBook()
  const household = scope === undefined && routeScope === SCOPE_HOUSEHOLD
  const spending = isSpending(search)
  const [at, setAt] = useState({ key, spending, list: 0 })
  let { list } = at
  if (key !== at.key) {
    if (type !== 'REPLACE' && (spending || at.spending)) list++
    setAt({ key, spending, list })
  }
  // Switching books starts the other book's list fresh: its store, selection
  // and open drawer belong to the book being left.
  return <TransactionList key={`${list}:${household ? 'household' : 'personal'}`} scope={scope} household={household} />
}

const isSpending = (search: string) => new URLSearchParams(search).get('spending') === '1'

function TransactionList({ scope, household }: { scope?: Scope; household: boolean }) {
  const { key, search, state } = useLocation()
  const bookScope = household ? SCOPE_HOUSEHOLD : SCOPE_PERSONAL
  // A list opened from a spending figure has its own store, so the user's own
  // filters and page are still there afterwards. So has one account's list.
  const [store] = useState(() => visitedLists.get(key) ?? (scope
    ? createTransactionsStore(SCOPE_PERSONAL, {
        account_id: scope.account.id,
        asset_id: scope.assetId,
        group_trades: scope.assetId === undefined && isBrokerage(scope.account),
      })
    : !household && isSpending(search) ? createTransactionsStore(SCOPE_PERSONAL, {}) : null))
  useEffect(() => { if (store != null) visitedLists.set(key, store) }, [key, store])
  const activeStore = store ?? (household ? useHouseholdTransactionsStore : useTransactionsStore)
  // The way back leads to the page of the list that was left. Any other visit
  // starts at the first one, except by a tab.
  const returning = useNavigationType() === 'POP' || isBackToTab(state)
  const [startOver] = useState(!returning)
  useLayoutEffect(() => { if (startOver) activeStore.setState({ page: 0 }) }, [activeStore, startOver])
  const origin = useOrigin()
  const {
    transactions, total, spendTotal, spendCurrency, spendComplete, reportsOnlyAccounts, loading, error, appliedSearch, page, pageSize,
    fetch, setFilter, setPage, create, setCategory, update, remove,
  } = useStore(activeStore)
  // The list on screen, also when it could not be read again.
  const filter = useStore(activeStore, (s) => s.filter)
  const answer = useLastAnswer(request({ filter, page, pageSize, scope: bookScope }).key)
  const stale = answer?.error != null && answer.data !== undefined
  const { accounts: allAccounts, loaded: accountsLoaded, fetch: fetchAccounts, error: accountsError } = useAccountsStore()
  const scopedAccount = scope?.account
  const householdAccounts = useHouseholdAccounts(household)
  const userID = useAuthStore((s) => s.user?.id)
  const accounts = useMemo(
    () => scopedAccount ? [scopedAccount] : household ? householdAccounts.visible : allAccounts,
    [allAccounts, household, householdAccounts.visible, scopedAccount],
  )
  const { categories, fetch: fetchCategories, error: categoriesError } = useCategoriesStore()
  const { rules, fetch: fetchRules, create: createRule } = useRulesStore()
  const canManageCategories = useAuthStore((s) => s.user?.is_admin === true)
  const tagsKey = `${bookScope}/tags`
  const [tags, setTags] = useState(() => answerTo<TagCount[]>(tagsKey).data ?? [])
  const [tagsFailed, setTagsFailed] = useState(false)
  const refreshTags = useCallback(() => {
    void refresh(tagsKey, () => listTransactionTags(bookScope))
      .then((read) => { setTags(read); setTagsFailed(false) })
      .catch(() => setTagsFailed(answerTo(tagsKey).data === undefined))
  }, [bookScope, tagsKey])
  const reloadHouseholdAccounts = householdAccounts.answer.reload
  const loadChoices = useCallback(() => {
    refreshTags()
    if (!scopedAccount && household) void reloadHouseholdAccounts()
    if (!scopedAccount && !household) void fetchAccounts()
    void fetchCategories()
    if (!household) void fetchRules()
  }, [fetchAccounts, fetchCategories, fetchRules, household, refreshTags, reloadHouseholdAccounts, scopedAccount])
  useEffect(loadChoices, [loadChoices])
  // A change to what the household shares reloads the shared account list;
  // the tag choices belong to that same list, so read them again too.
  const sharedAccountRows = householdAccounts.answer.data
  useEffect(() => { if (household && sharedAccountRows !== undefined) refreshTags() }, [household, sharedAccountRows, refreshTags])
  const accountsReady = household ? householdAccounts.answer.data !== undefined : accountsLoaded
  const accountsFailure = household ? householdAccounts.answer.error != null && householdAccounts.answer.data === undefined : accountsError != null && !accountsLoaded
  const missing = [
    !scopedAccount && accountsFailure && (household ? 'your shared accounts' : 'your accounts'),
    categoriesError && 'your categories',
    tagsFailed && 'your tags',
  ].filter((name) => typeof name === 'string')

  const [selecting, setSelecting] = useState(false)
  const actions = useTransactionActions(activeStore, () => setSelecting(false))
  const { selected, select } = actions
  const onFilterChange = useCallback((next: Parameters<typeof setFilter>[0]) => {
    setSelecting(false)
    select([])
    setFilter(next)
  }, [select, setFilter])
  const filters = useTransactionFilters({ scoped: scope !== undefined, spending: !scope && isSpending(search), accounts, accountsRead: accountsReady, categories, apply: onFilterChange })
  const { focusID } = filters
  useOnReturn(fetch)
  const version = scope?.version ?? 0
  const [loadedVersion] = useState(version)
  useEffect(() => { if (version > loadedVersion) void fetch() }, [version, loadedVersion, fetch])
  // The drawer that is open under any dialog: a transaction, a trade, or one
  // side of that trade.
  const [tx, showTransaction] = useState<number>()
  const open = { trade: filters.trade, tx }
  const setOpen = (next: { trade?: number; tx?: number }) => {
    if (next.trade !== open.trade) filters.selectTrade(next.trade)
    showTransaction(next.tx)
    // What the last edit did is about the transaction it was made in.
    if (next.tx !== undefined) actions.dismiss()
  }
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [newRule, setNewRule] = useState<string | null>(null)
  const close = useCallback(() => setDialog(null), [])
  // Every change on this page changes or reloads the list, so the count
  // follows the list.
  const [waiting, setWaiting] = useState(0)
  const organizes = scope === undefined && !household
  useEffect(() => {
    if (!organizes || loading) return
    let live = true
    activeStore.getState().countWaiting().then((n) => { if (live) setWaiting(n) }, () => { /* the count stays as it was */ })
    return () => { live = false }
  }, [activeStore, organizes, loading, transactions])

  useEffect(() => {
    if (focusID == null || loading || !transactions.some((t) => t.id === focusID)) return
    document.getElementById(`transaction-${focusID}`)?.scrollIntoView?.({ block: 'center' })
  }, [focusID, loading, transactions])

  const accountByID = useMemo(() => mapByID(accounts), [accounts])
  const categoryByID = useMemo(() => mapByID(categories), [categories])
  const assetByID = useKnownAssets(transactions)
  const partners = useMemo(() => tradePartners(transactions), [transactions])
  // The term the rows on screen were loaded with, not the next one being typed
  // or one whose request is still in flight or failed.
  const searchTerm = appliedSearch
  const resultIDs = useMemo(() => new Set(transactions.map((t) => t.id)), [transactions])
  // Only rows on screen can be selected, and in the household only the
  // reader's own: another member's rows are read-only.
  const selectable = transactions.filter((t) => (t.kind === 'flow' || t.kind === undefined) && (!household || t.user_id === userID))
  const editableRow = (t: Transaction) => !household || t.user_id === userID
  const selectedRows = selectable.filter((t) => actions.selected.has(t.id))
  const allSelected = selectable.length > 0 && selectedRows.length === selectable.length

  const reload = () => { void fetch() }
  const reloadWithAccount = () => {
    scope?.refreshAccount()
    void fetch()
  }
  const currencyOf = (tx: Transaction) => assetByID.get(tx.asset_id)?.symbol ?? accountByID.get(tx.account_id)?.currency ?? 'USD'
  const isTransfer = (tx: Transaction) => uncounted(tx, categoryByID.get(tx.category_id ?? 0))
  const newCategory = canManageCategories
    ? (name: string, apply: (category: Category) => void) => setDialog({ kind: 'category', name, apply })
    : undefined
  const pages = Math.max(1, Math.ceil(total / pageSize))
  const showAccount = !scope && (household || !filters.accountID)
  const canSelect = selectable.length > 0
  const showSelecting = selecting && canSelect
  // A row that left the screen cannot stay selected for a bulk edit.
  useEffect(() => {
    if (!selecting) return
    const visible = new Set(selectable.map((t) => t.id))
    const kept = [...selected].filter((id) => visible.has(id))
    if (kept.length !== selected.size) select(kept)
  }, [selecting, selectable, selected, select])
  const toggleSelecting = () => {
    select([])
    setSelecting((active) => !active)
  }
  const changePage = (next: number) => {
    setSelecting(false)
    select([])
    setPage(next)
  }

  const find = (id?: number) => id === undefined ? undefined
    : transactions.find((t) => t.id === id) ?? [...partners.values()].find((t) => t.id === id)
  const tradeOf = (t?: Transaction) => {
    const partner = t && partners.get(t.id)
    return partner && tradeSides(t, partner, accountByID.get(t.account_id))
  }
  // Every row and drawer edits the category the same way. The store shows a
  // failure. A trade's other side from another page is not in the store, so
  // the list loads again to show its change.
  const categorize = (t: Transaction, categoryID: number | null) => {
    void setCategory(t.id, categoryID).then((edit) => {
      actions.followed(edit)
      if (!edit.followed && !transactions.some((other) => other.id === t.id)) reload()
    }, () => {})
  }
  const categoryEdits = (t: Transaction) => ({
    category: categoryByID.get(t.category_id ?? 0),
    categories,
    onCategoryChange: (categoryID: number | null) => categorize(t, categoryID),
    onNewCategory: newCategory && ((name: string) => newCategory(name, (c) => categorize(t, c.id))),
  })
  const filterByTag = (tag: string) => {
    filters.setTag(tag)
    setOpen({})
  }

  const renderRow = (t: Transaction) => {
    const account = accountByID.get(t.account_id)
    const trade = tradeOf(t)
    const own = editableRow(t)
    const owner = household ? (own ? 'You' : 'Household member') : undefined
    if (trade) {
      const partner = partners.get(t.id)!
      // The pair is shown once, where its newer side is.
      if (partner.id > t.id && partners.has(partner.id)) return null
      return (
        <PairedTradeRow
          key={t.id}
          trade={trade}
          account={account}
          showAccount={showAccount}
          selecting={showSelecting}
          search={searchTerm}
          // An attached trade_partner on an asset list is shown for context,
          // but was not returned by the query and is not a match reason.
          searchLegs={[trade.security, trade.cash].filter((leg) => resultIDs.has(leg.id))}
          assetByID={assetByID}
          categoryByID={categoryByID}
          owner={owner}
          onOpen={() => setOpen({ trade: t.id })}
        />
      )
    }
    return (
      <TransactionRow
        key={t.id}
        tx={t}
        account={account}
        showAccount={showAccount}
        selecting={showSelecting}
        asset={assetByID.get(t.asset_id)}
        {...categoryEdits(t)}
        selected={actions.selected.has(t.id)}
        search={searchTerm}
        focused={focusID === t.id}
        owner={owner}
        locked={!own}
        onSelect={() => actions.toggle(t.id)}
        onTagClick={filterByTag}
        onSplit={() => setDialog({ kind: 'split', tx: t })}
        onOpen={() => setOpen({ tx: t.id })}
      />
    )
  }
  const shownTrade = tradeOf(find(open.trade))
  const shown = find(open.tx)
  const pageActions = household ? null : (
        <>
          {organizes && (
            <OrganizeTransactions
              waiting={waiting}
              accountName={(id) => accountByID.get(id)?.name}
              onChange={() => {
                void fetchCategories()
                actions.select([])
                actions.dismiss()
                reload()
                refreshTags()
              }}
            />
          )}
          {organizes && <button type="button" onClick={() => setDialog({ kind: 'import' })} className="btn"><Upload size={16} /> Import</button>}
          <button type="button" onClick={() => setDialog({ kind: 'add' })} aria-label="Add transaction" className={`btn ${organizes ? 'btn-primary' : ''}`}>
            <Plus size={16} /> <span>Add<span className="max-md:hidden"> transaction</span></span>
          </button>
        </>
  )

  return (
    <div>
      {origin && !scope && <BackLink to={origin.path} label={origin.label} />}
      {scope ? (
        <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
          <h2 className="card-title">Transactions <span className="ml-1 text-sm font-normal text-sub">{total}</span></h2>
          <div className="flex flex-wrap items-center gap-2">
            <PeriodPicker name="Transaction period" choice={filters.choice} period={filters.period} onChange={filters.setPeriod} />
            {scope.assetId === undefined && pageActions}
          </div>
        </div>
      ) : (
        <PageHeader
          title="Transactions"
          sub={transactionCount(total)}
          time={<PeriodPicker name="Transaction period" choice={filters.choice} period={filters.period} onChange={filters.setPeriod} />}
          scope={<ScopeSwitch />}
        >
          {pageActions}
        </PageHeader>
      )}

      {household && reportsOnlyAccounts > 0 && (
        <p role="status" className="note mb-4">
          {reportsOnlyAccounts === 1
            ? '1 shared account is shared for reports only, so its transactions are not listed here.'
            : `${reportsOnlyAccounts} shared accounts are shared for reports only, so their transactions are not listed here.`}
        </p>
      )}
      {filters.account && (
        <AccountHeader
          account={filters.account}
          readOnly={household}
          onUpdateBalance={() => { if (filters.account) setDialog({ kind: 'balance', account: filters.account }) }}
          onShowAll={() => filters.setAccountID('')}
        />
      )}
      {stale && <StaleNote answers={[answer]} retry={reload} />}
      {error && !shown && !stale && (
        <div role="alert" className="note note-error mb-4">
          {error}{scope && <> <button type="button" className="min-h-10 font-medium underline" onClick={reload}>Try again</button></>}
        </div>
      )}
      {missing.length > 0 && <div className="mb-4"><LoadFailed what={missing.join(' and ')} retry={loadChoices} /></div>}
      {filters.spending && <SpendingBanner filters={filters} total={total} spendTotal={spendTotal} spendCurrency={spendCurrency} spendComplete={spendComplete} />}
      {focusID != null && (
        <div className="note note-info mb-4 flex flex-wrap items-center gap-2">
          <span>Showing transaction #{focusID}.</span>
          <button type="button" onClick={filters.clearFocus} className="font-medium underline hover:text-accent-hover">Show all transactions</button>
        </div>
      )}

      <section aria-label="Transaction list" className="card">
        <TransactionFilterBar
          filters={filters}
          scoped={scope !== undefined}
          showRules={!household}
          total={total}
          accounts={accounts}
          categories={categories}
          tags={tags}
          canSelect={canSelect}
          selecting={showSelecting}
          onToggleSelecting={toggleSelecting}
        />
        {showSelecting && (
          <BulkActionsBar
            rows={selectedRows}
            selectableCount={selectable.length}
            actions={actions}
            categories={categories}
            categoryByID={categoryByID}
            onNewCategory={newCategory}
          />
        )}
        {transactions.length > 0 ? (
          <TransactionTable
            showAccount={showAccount}
            selecting={showSelecting}
            allSelected={allSelected}
            selectedCount={selectedRows.length}
            selectableCount={selectable.length}
            onSelectAll={showSelecting && canSelect ? () => actions.select(allSelected ? [] : selectable.map((t) => t.id)) : undefined}
          >
            {transactions.map(renderRow)}
          </TransactionTable>
        ) : loading ? (
          <div className="empty border-t border-line">Loading…</div>
        ) : !(error && total === 0) && (
          <div className="empty border-t border-line">
            <EmptyTransactions
              filters={filters}
              total={total}
              scope={scope && (scope.assetId === undefined ? 'account' : 'asset')}
              hasAccounts={accounts.length > 0}
              household={household}
              onShowPage={() => changePage(Math.min(page, pages - 1))}
            />
          </div>
        )}
        {(pages > 1 || page > 0) && (
          <div className="border-t border-line px-3.5 py-3 md:px-5"><Pagination page={page} pages={pages} onPage={changePage} loading={loading} /></div>
        )}
      </section>

      {shownTrade && (
        <TradeDrawer
          trade={shownTrade}
          account={accountByID.get(shownTrade.security.account_id)}
          assetByID={assetByID}
          categoryByID={categoryByID}
          showInvestmentsLink={!(household && shownTrade.security.user_id !== userID)}
          onOpen={(leg) => setOpen({ trade: open.trade, tx: leg.id })}
          onClose={() => setOpen({})}
        />
      )}
      {shown && (
        <TransactionDrawer
          tx={shown}
          error={error}
          note={actions.outcome && { message: actions.outcome.message, busy: actions.busy, onUndo: actions.outcome.undo && (() => void actions.outcome?.undo?.()) }}
          account={accountByID.get(shown.account_id)}
          asset={assetByID.get(shown.asset_id)}
          readOnly={household && shown.user_id !== userID}
          readOnlyFixedAssets={household ? householdAccounts.visible.filter((a) => a.account_type === 'fixed_asset') : []}
          canCreateRule={!household}
          {...categoryEdits(shown)}
          categoryByID={categoryByID}
          onFixedAssetChange={(assetID) => { void update(shown.id, { fixed_asset_account_id: assetID }).catch(() => { /* the drawer says why */ }) }}
          onSplit={() => setDialog({ kind: 'split', tx: shown })}
          onEdit={() => setDialog({ kind: 'details', tx: shown })}
          onRecords={() => setDialog({ kind: 'records', tx: shown })}
          onCreateRule={() => setDialog({ kind: 'rule', tx: shown })}
          onToggleHidden={() => { void update(shown.id, { hidden: shown.hidden_at == null }).catch(() => { /* the drawer says why */ }) }}
          onTagClick={filterByTag}
          onDelete={() => setDialog({ kind: 'delete', tx: shown })}
          onClose={() => setOpen({ trade: open.trade })}
        />
      )}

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
          onImported={reload}
          onUndone={reload}
        />
      )}
      {dialog?.kind === 'balance' && (
        <UpdateBalanceModal
          account={dialog.account}
          onClose={close}
          onUpdated={() => {
            void fetchAccounts()
            reload()
          }}
        />
      )}
      {dialog?.kind === 'split' && (
        <SplitTransactionModal tx={dialog.tx} currency={currencyOf(dialog.tx)} categories={categories} onClose={close} onSaved={reload} />
      )}
      {dialog?.kind === 'details' && (
        <EditDetailsModal
          tx={dialog.tx}
          currency={currencyOf(dialog.tx)}
          suggestions={tags}
          showTotalCost={showsTotalCost(dialog.tx, accountByID.get(dialog.tx.account_id), categoryByID)}
          onClose={close}
          onSaved={() => { refreshTags(); reload() }}
        />
      )}
      {dialog?.kind === 'delete' && (
        <DeleteTransactionDialog
          tx={dialog.tx}
          canHide={dialog.tx.kind === 'flow' && dialog.tx.hidden_at == null && !isTransfer(dialog.tx)}
          onClose={close}
          onDelete={async () => {
            await remove(dialog.tx.id)
            reloadWithAccount()
          }}
          onHide={async () => { await update(dialog.tx.id, { hidden: true }) }}
        />
      )}
      {dialog?.kind === 'rule' && (
        <RuleFormModal
          mode="create"
          categories={categories}
          defaults={{
            // Match the ledger's own text, not the readable CSV title: a rule
            // is a matching key, and #1117 display names are not.
            pattern: dialog.tx.merchant_name?.trim() || dialog.tx.description_clean?.trim() || dialog.tx.description?.trim() || '',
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
      {dialog?.kind === 'records' && (
        <SourceRecordsModal
          title="Original records"
          sub={txDisplayName(dialog.tx)}
          accountID={dialog.tx.account_id}
          transactionID={dialog.tx.id}
          onClose={close}
        />
      )}

      {actions.outcome && !shown && (
        <Toast
          message={actions.outcome.message}
          busy={actions.busy}
          onAction={actions.outcome.undo && (() => void actions.outcome?.undo?.())}
          onDismiss={actions.dismiss}
        />
      )}
      {newRule !== null && <RuleCreatedToast key={newRule} pattern={newRule} onApplied={reload} onDismiss={() => setNewRule(null)} />}
    </div>
  )
}
