import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { LoadFailed } from '../LoadFailed'
import { ModalShell } from '../ModalShell'
import { NewCategoryDialog } from '../NewCategoryDialog'
import { DeleteTransactionDialog } from '../DeleteTransactionDialog'
import { EditDetailsModal } from '../EditDetailsModal'
import { RuleFormModal } from '../RuleFormModal'
import { SplitTransactionModal } from '../SplitTransactionModal'
import { SourceRecordsModal } from '../transactions/SourceRecordsModal'
import { EditNote } from '../transactions/EditNote'
import { TransactionDrawer } from '../transactions/TransactionDrawer'
import { undoChange } from '../../api/changes'
import {
  categorizeTransaction,
  deleteTransaction,
  listTransactionTags,
  listTransactions,
  updateTransaction,
} from '../../api/transactions'
import { useReportTransactions } from '../../hooks/useReportTransactions'
import { followedText } from '../../hooks/useTransactionActions'
import { subDecimal } from '../../lib/decimal'
import { errMsg } from '../../lib/errors'
import { rangeLabel } from '../../lib/month'
import { num } from '../../lib/money'
import type { ReportDetailQuery } from '../../lib/reports'
import { mapByID, uncounted } from '../../lib/transactionRows'
import { txDisplayName } from '../../lib/txName'
import { useAccountsStore } from '../../store/accountsStore'
import { showsTotalCost } from '../../lib/totalCost'
import { useAssetsStore } from '../../store/assetsStore'
import { useAuthStore } from '../../store/authStore'
import { useCategoriesStore } from '../../store/categoriesStore'
import { useRulesStore } from '../../store/rulesStore'
import type { Category } from '../../types/category'
import type { CreateRuleInput } from '../../types/categorizationRule'
import type { ReportSummary } from '../../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../../types/scope'
import type { TagCount, Transaction } from '../../types/transaction'

type Dialog =
  | { kind: 'split' | 'details' | 'delete' | 'records' | 'rule'; tx: Transaction }

// ReportTransactions is the drill-down behind one report selection.
// The list and its footer total come from /reports/transactions with the same
// filters and grouping as the summary. One of the reader's own rows opens the existing
// TransactionDrawer and its dialogs; every saved change reloads both the
// summary and this list so the selected figures stay in step with the ledger.
export function ReportTransactions({ scope, report, query, version, name, amount, onClose, onChanged, onFilterTag }: {
  scope: Scope
  report: Pick<ReportSummary, 'currency'>
  query: ReportDetailQuery
  version: number
  name: string
  amount: string | null
  onClose: () => void
  onChanged: () => void
  onFilterTag: (tag: string) => void
}) {
  const { details, rows, total, amountTotal, loading, loadingMore, moreError, error, hasMore, retry, loadMore } =
    useReportTransactions(scope, query, version)
  const household = scope === SCOPE_HOUSEHOLD
  const accounts = useAccountsStore((state) => state.accounts)
  const fetchAccounts = useAccountsStore((state) => state.fetch)
  const categories = useCategoriesStore((state) => state.categories)
  const fetchCategories = useCategoriesStore((state) => state.fetch)
  const assets = useAssetsStore((state) => state.assets)
  const fetchAssets = useAssetsStore((state) => state.fetch)
  const rules = useRulesStore((state) => state.rules)
  const fetchRules = useRulesStore((state) => state.fetch)
  const createRule = useRulesStore((state) => state.create)
  const canManageCategories = useAuthStore((state) => state.user?.is_admin === true)

  const [openId, setOpenId] = useState<number | null>(null)
  const [tx, setTx] = useState<Transaction | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)
  const [reloadTx, setReloadTx] = useState(0)
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [tags, setTags] = useState<TagCount[]>([])
  const [adding, setAdding] = useState<{ name: string; apply: (category: Category) => void } | null>(null)
  const [followed, setFollowed] = useState<{ message: string; receiptID: number } | null>(null)
  const [undoing, setUndoing] = useState(false)
  const bodyRef = useRef<HTMLDivElement>(null)
  const scrollPanel = useRef<HTMLElement | null>(null)
  const scrollPosition = useRef(0)

  // ModalShell scrolls its panel, not the page. Remember where the list was
  // before a refresh replaces rows, and put the panel back after the reload.
  useEffect(() => {
    const panel = bodyRef.current?.closest<HTMLElement>('[role="dialog"]') ?? null
    scrollPanel.current = panel
    if (!panel) return
    const onScroll = () => { scrollPosition.current = panel.scrollTop }
    panel.addEventListener('scroll', onScroll, { passive: true })
    return () => {
      panel.removeEventListener('scroll', onScroll)
      if (scrollPanel.current === panel) scrollPanel.current = null
    }
  }, [])

  useLayoutEffect(() => {
    const panel = scrollPanel.current
    if (panel && scrollPosition.current > 0 && panel.scrollTop !== scrollPosition.current) {
      panel.scrollTop = scrollPosition.current
    }
  }, [rows, details])

  useEffect(() => {
    void fetchAccounts()
    void fetchCategories()
    void fetchAssets()
    void fetchRules()
  }, [fetchAccounts, fetchCategories, fetchAssets, fetchRules])

  useEffect(() => {
    if (openId == null) return
    let cancelled = false
    listTransactionTags().then(
      (list) => { if (!cancelled) setTags(list) },
      () => { /* tags are optional suggestions for Edit details */ },
    )
    return () => { cancelled = true }
  }, [openId])

  useEffect(() => {
    if (openId == null) return
    let cancelled = false
    // setState only runs in the promise callbacks, never synchronously in the effect body.
    listTransactions({ transaction_id: openId, limit: 1 }).then(
      ({ items }) => {
        if (cancelled) return
        const found = items.find((item) => item.id === openId) ?? items[0]
        if (!found) setLoadError('This transaction is no longer available.')
        else setTx(found)
      },
      (err) => { if (!cancelled) setLoadError(errMsg(err)) },
    )
    return () => { cancelled = true }
  }, [openId, reloadTx])

  const openDrawer = (id: number) => {
    setTx(null)
    setLoadError(null)
    setActionError(null)
    setFollowed(null)
    setTags([])
    setOpenId(id)
  }
  const closeDrawer = () => {
    setOpenId(null)
    setTx(null)
    setLoadError(null)
    setActionError(null)
  }

  // The store holds the reader's own accounts, whatever they share. In a
  // household the rows of other members stay as they are: nothing opens an
  // editor or the source records.
  const accountByID = useMemo(() => mapByID(accounts), [accounts])
  const categoryByID = useMemo(() => mapByID(categories), [categories])
  const assetByID = useMemo(() => mapByID(assets), [assets])
  const currency = details?.currency ?? report.currency
  const directionName = query.direction === 'spending' ? 'Spending'
    : query.direction === 'income' ? 'Income'
      : query.direction === 'principal' ? 'Principal and fixed assets' : 'Net'
  const help = query.direction === 'spending'
    ? 'Spending amounts · Refunds subtract'
    : query.direction === 'income'
      ? 'Income amounts · Corrections subtract'
      : query.direction === 'principal'
        ? 'Loan principal and fixed asset payments · Refunds subtract'
        : 'Money in (+) and out (−)'
  const range = rangeLabel(query.from, query.to)
  const listed = details && (!household || total > 0) ? ` · ${total} ${total === 1 ? 'transaction' : 'transactions'}` : ''
  const sub = `${household ? 'Household' : 'Personal'} · ${range}${listed}`
  const reportsOnly = details?.reports_only_amount
  const outflows = details?.other_outflows ?? []
  const showReportsOnly = reportsOnly != null && num(reportsOnly) !== 0

  const changed = () => {
    setReloadTx((n) => n + 1)
    onChanged()
  }
  const applyCategory = (categoryID: number | null) => {
    if (!tx) return
    setActionError(null)
    categorizeTransaction(tx.id, categoryID).then(
      ({ followed: count, receipt_id: receiptID }) => {
        setFollowed(count && receiptID ? { message: followedText(count), receiptID } : null)
        changed()
      },
      (err) => setActionError(errMsg(err)),
    )
  }
  const applyFixedAsset = (assetID: number | null) => {
    if (!tx) return
    setActionError(null)
    updateTransaction(tx.id, { fixed_asset_account_id: assetID }).then(
      () => { changed() },
      (err) => setActionError(errMsg(err)),
    )
  }
  const undoFollowed = () => {
    if (!followed) return
    setUndoing(true)
    undoChange(followed.receiptID).then(
      () => { setFollowed(null); changed() },
      () => setFollowed({ ...followed, message: 'Could not undo that. Nothing was changed; try again.' }),
    ).finally(() => setUndoing(false))
  }
  const note = followed && { message: followed.message, busy: undoing, onUndo: undoFollowed }
  const toggleHidden = () => {
    if (!tx) return
    setActionError(null)
    updateTransaction(tx.id, { hidden: tx.hidden_at == null }).then(
      () => { closeDrawer(); changed() },
      (err) => setActionError(errMsg(err)),
    )
  }
  const txCurrency = (target: Transaction) =>
    assetByID.get(target.asset_id)?.symbol ?? accountByID.get(target.account_id)?.currency ?? currency

  return (
    <>
      <ModalShell look="drawer" size="lg" title={name} sub={sub} onClose={onClose} dismissable>
        <p className="border-b border-line px-4 py-2.5 text-xs text-sub md:px-6">{help}</p>
        <div className="sheet-body" ref={bodyRef}>
          {note && <div className="mb-3"><EditNote {...note} /></div>}
          {error ? (
            <LoadFailed what="these transactions" retry={retry} />
          ) : loading ? (
            <div className="empty" role="status">Loading…</div>
          ) : rows.length === 0 && !showReportsOnly && outflows.length === 0 ? (
            <div className="empty">
              No matching transactions. Try another date range or clear your filters.
            </div>
          ) : (
            <ul aria-label={`${name} transactions`} className="divide-y divide-line">
              {rows.map((row) => {
                const readOnly = household && !accountByID.has(row.account_id)
                const content = (
                  <>
                    <span className="min-w-0 flex-1">
                      <span className="block text-sm font-semibold text-ink">{row.merchant}</span>
                      <span className="block text-xs text-sub">
                        <DateDisplay value={row.date} /> · {row.account_name}
                      </span>
                      <span className="mt-0.5 block text-xs text-sub">
                        {row.categories.length > 0 ? row.categories.join(' + ') : 'Uncategorized'}
                        {row.loan_part === 'receipt' ? ' · Payment received' : row.principal_repayment ? ' · Principal repayment' : row.refund ? ' · Refund' : ''}{row.split ? ' · Split' : ''}
                      </span>
                    </span>
                    <span className="flex shrink-0 items-center gap-1.5">
                      <AmountDisplay
                        amount={row.amount}
                        currency={currency}
                        showPlus={query.direction === 'net'}
                        className="font-semibold text-ink"
                      />
                      {!readOnly && <ChevronRight size={16} aria-hidden="true" className="text-soft" />}
                    </span>
                  </>
                )
                return (
                  <li key={row.transaction_id}>
                    {readOnly ? (
                      <div className="flex min-h-14 w-full items-center gap-3 py-3 text-left">{content}</div>
                    ) : (
                      <button
                        type="button"
                        onClick={() => openDrawer(row.transaction_id)}
                        className="flex min-h-14 w-full items-center gap-3 py-3 text-left"
                      >
                        {content}
                      </button>
                    )}
                  </li>
                )
              })}
            </ul>
          )}
          {hasMore && (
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
          {showReportsOnly && (
            <div className="flex min-h-14 flex-wrap items-center justify-between gap-3 border-t border-line py-3 text-sm">
              <span className="min-w-0 flex-1 font-medium text-body">From accounts shared for reports only</span>
              <AmountDisplay
                amount={reportsOnly!}
                currency={currency}
                showPlus={query.direction === 'net'}
                className="shrink-0 font-semibold text-ink"
              />
            </div>
          )}
          {outflows.map((item) => (
            <div key={item.key} className="flex min-h-14 flex-wrap items-center justify-between gap-3 border-t border-line py-3 text-sm">
              <span className="min-w-0 flex-1 font-medium text-body">{item.name}</span>
              <AmountDisplay amount={subDecimal('0', item.amount)} currency={currency} showPlus className="shrink-0 font-semibold text-ink" />
            </div>
          ))}
        </div>
        <div className="sheet-foot">
          <div className="flex w-full flex-wrap items-center justify-between gap-3">
            <div className="min-w-0">
              <div className="text-xs text-sub">{directionName} · {currency}</div>
              <div className="text-lg font-semibold tracking-[-0.03em] text-ink">
                <AmountDisplay amount={amountTotal ?? amount} currency={currency} showPlus={query.direction === 'net'} />
              </div>
            </div>
            <button type="button" className="btn btn-primary" onClick={onClose}>Back to report</button>
          </div>
        </div>
      </ModalShell>

      {openId != null && tx && (
        <TransactionDrawer
          tx={tx}
          error={actionError}
          note={note}
          account={accountByID.get(tx.account_id)}
          asset={assetByID.get(tx.asset_id)}
          categories={categories}
          category={categoryByID.get(tx.category_id ?? 0)}
          categoryByID={categoryByID}
          onCategoryChange={applyCategory}
          onFixedAssetChange={applyFixedAsset}
          onNewCategory={canManageCategories
            ? (categoryName) => setAdding({ name: categoryName, apply: (category) => applyCategory(category.id) })
            : undefined}
          onSplit={() => setDialog({ kind: 'split', tx })}
          onEdit={() => setDialog({ kind: 'details', tx })}
          onRecords={() => setDialog({ kind: 'records', tx })}
          onCreateRule={() => setDialog({ kind: 'rule', tx })}
          onToggleHidden={toggleHidden}
          onTagClick={(tag) => { closeDrawer(); onClose(); onFilterTag(tag) }}
          onDelete={() => setDialog({ kind: 'delete', tx })}
          onClose={closeDrawer}
        />
      )}
      {openId != null && !tx && (
        <ModalShell title="Transaction" onClose={closeDrawer} dismissable>
          <div className="sheet-body">
            {loadError ? (
              <p role="alert" className="note note-error">
                {loadError}{' '}
                <button
                  type="button"
                  className="font-medium underline"
                  onClick={() => { setLoadError(null); setReloadTx((n) => n + 1) }}
                >
                  Retry
                </button>
              </p>
            ) : (
              <p role="status">Loading…</p>
            )}
          </div>
        </ModalShell>
      )}
      {dialog?.kind === 'split' && (
        <SplitTransactionModal
          tx={dialog.tx}
          currency={txCurrency(dialog.tx)}
          categories={categories}
          onClose={() => setDialog(null)}
          onSaved={changed}
        />
      )}
      {dialog?.kind === 'details' && (
        <EditDetailsModal
          tx={dialog.tx}
          currency={txCurrency(dialog.tx)}
          suggestions={tags}
          showTotalCost={showsTotalCost(dialog.tx, accountByID.get(dialog.tx.account_id), categoryByID)}
          onClose={() => setDialog(null)}
          onSaved={changed}
        />
      )}
      {dialog?.kind === 'delete' && (
        <DeleteTransactionDialog
          tx={dialog.tx}
          canHide={dialog.tx.kind === 'flow' && dialog.tx.hidden_at == null
            && !uncounted(dialog.tx, categoryByID.get(dialog.tx.category_id ?? 0))}
          onClose={() => setDialog(null)}
          onDelete={async () => {
            await deleteTransaction(dialog.tx.id)
            closeDrawer()
            changed()
          }}
          onHide={async () => {
            await updateTransaction(dialog.tx.id, { hidden: true })
            closeDrawer()
            changed()
          }}
        />
      )}
      {dialog?.kind === 'records' && (
        <SourceRecordsModal
          title="Original records"
          sub={txDisplayName(dialog.tx)}
          accountID={dialog.tx.account_id}
          transactionID={dialog.tx.id}
          onClose={() => setDialog(null)}
        />
      )}
      {dialog?.kind === 'rule' && (
        <RuleFormModal
          mode="create"
          categories={categories}
          defaults={{
            pattern: dialog.tx.merchant_name?.trim() || dialog.tx.description_clean?.trim() || dialog.tx.description?.trim() || '',
            match_type: 'contains',
            category_id: dialog.tx.category_id ?? undefined,
            priority: Math.max(0, ...rules.map((rule) => rule.priority)) + 10,
          }}
          onClose={() => setDialog(null)}
          onSubmit={async (input) => {
            await createRule(input as CreateRuleInput)
            setDialog(null)
          }}
        />
      )}
      {adding && (
        <NewCategoryDialog
          initialName={adding.name}
          onCreated={(category) => {
            const apply = adding.apply
            setAdding(null)
            apply(category)
          }}
          onCancel={() => setAdding(null)}
        />
      )}
    </>
  )
}
