import { Check, Eye, EyeOff, Pencil, Scissors, Sparkles, Tag, Trash2 } from 'lucide-react'
import { Link } from 'react-router-dom'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryPicker } from '../CategoryPicker'
import { DateDisplay } from '../DateDisplay'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { type RowAction, RowActionsMenu } from '../RowActionsMenu'
import { txDisplayName, txSecondaryDescription } from '../../lib/txName'
import { effectiveDecimals, excludedAsTransfer, isCashUnit, tradeLeg } from '../../lib/transactionRows'
import { TradeLegAmount } from './TradeLegAmount'

type RowProps = {
  tx: Transaction
  focused?: boolean
  account?: Account
  // false when the list is filtered to this one account (#675).
  showAccount?: boolean
  asset?: Asset
  categories: Category[]
  currentCategory?: Category
  onCategoryChange: (catID: number | null) => void
  // Offers "+ New category" in the row picker (#581/#959) when set.
  onNewCategory?: (name: string) => void
  onCreateRule: () => void
  // Opens the split modal (#438); absent for rows that can't be split.
  onSplit?: () => void
  // Hide/unhide from spending and budgets (#465); absent for non-flow rows.
  onToggleHidden?: () => void
  // Tags (#544): open the editor / filter the list by a tag chip.
  onEditTags?: () => void
  // Opens the merchant/notes editor (#569).
  onEditDetails?: () => void
  onTagClick?: (tag: string) => void
  onDelete: () => void
  // Review state (#424). Absent for rows that don't take part in review
  // (legs of an expanded paired trade).
  selected?: boolean
  onSelect?: () => void
  onToggleReviewed?: () => void
  // Optional indent for rows rendered as legs of an expanded paired
  // trade. Keeps the visual hierarchy clear.
  indented?: boolean
}

const PENDING_HINT = 'Your bank hasn’t posted this yet. Your edits will carry over when it posts.'

export function TransactionRow({ tx, focused, account, showAccount = true, asset, categories, currentCategory, onCategoryChange, onNewCategory, onCreateRule, onSplit, onToggleHidden, onEditTags, onEditDetails, onTagClick, onDelete, indented, selected, onSelect, onToggleReviewed }: RowProps) {
  // Per ADR-0013, the unit on a transaction is asset_id. A cash row falls back
  // to the account currency for older rows without an id; a security row only
  // uses its own symbol, never the account currency while that symbol loads.
  const isCash = isCashUnit(tx.asset_id, asset, account)
  const currency = asset?.symbol ?? (isCash ? account?.currency ?? 'USD' : undefined) ?? '—'
  const trade = tx.kind === 'trade_leg' ? tradeLeg(tx, asset, account) : null
  const amount = trade ? <TradeLegAmount leg={tx} asset={asset} account={account} /> : (
    <AmountDisplay
      amount={tx.amount}
      currency={currency}
      fractionDigits={isCash ? undefined : effectiveDecimals(tx.amount)}
      signed
    />
  )
  // opening_balance/adjustment rows are reconciliation facts (ADR-0017), not
  // ordinary flow — flag them visually and link to the per-account
  // reconciliation view (#370) rather than letting them blend into spending.
  const isReconciling = tx.kind === 'opening_balance' || tx.kind === 'adjustment'
  const reviewable = onToggleReviewed != null && tx.kind === 'flow'
  const unreviewed = reviewable && tx.reviewed_at == null
  const label = tx.description ?? tx.merchant_name ?? 'transaction'
  // Rows lead with the name the user recognises (#579); the raw bank string
  // stays in its own column (desktop) or the meta line (phone).
  const displayName = trade?.name ?? (txDisplayName(tx) || '—')
  const rawDescription = trade ? tx.description : txSecondaryDescription(tx)
  const splitCount = tx.splits?.length ?? 0
  const tags = tx.tags ?? []
  // A row already out of spending as a transfer gets no "Hide from
  // spending" (#643); one hidden before it paired can still be unhidden.
  const hideable = onToggleHidden != null && tx.kind === 'flow' &&
    (tx.hidden_at != null || !excludedAsTransfer(tx, currentCategory))
  const hidden = hideable && tx.hidden_at != null
  // A bank row the user deleted that sync brought back (#696): say why it's
  // here until it's reviewed.
  const restoredAfterDelete = tx.restored_after_user_delete_at != null && tx.reviewed_at == null
  const splittable = onSplit != null && tx.kind === 'flow'
  const stale = splitCount > 0 && tx.splits_need_attention === true
  // A Transfer-category row is excluded from spending/income/budgets
  // (#461) — say so, otherwise the list and Insights look inconsistent.
  const movesMoney = tx.kind === 'flow' && excludedAsTransfer(tx, currentCategory)
  const categorySelect = splitCount > 0 ? (
    <button
      type="button"
      onClick={onSplit}
      aria-label={stale ? `Re-split ${label}: amount changed` : `Edit split for ${label}`}
      className={stale
        ? 'min-h-9 rounded border border-amber-300 bg-amber-50 px-2 py-1 text-sm text-amber-900 hover:bg-amber-100'
        : 'min-h-9 rounded border border-indigo-200 bg-indigo-50 px-2 py-1 text-sm text-indigo-800 hover:bg-indigo-100'}
    >
      {stale ? 'Amount changed · re-split' : `Split · ${splitCount} categories`}
    </button>
  ) : (
    // Cap the picker's intrinsic width so a long path truncates instead of
    // widening the table cell on phones or desktop (#579/#959).
    <div className="min-w-0 w-full max-w-[calc(100vw-11.5rem)] md:max-w-60">
      <CategoryPicker
        label={`Category for ${label}`}
        value={currentCategory ? String(currentCategory.id) : ''}
        placeholder="Uncategorized"
        categories={categories}
        extras={[{ value: '', label: 'Uncategorized' }]}
        onChange={(value) => onCategoryChange(value === '' ? null : Number(value))}
        onNew={onNewCategory}
      />
    </div>
  )
  const note = tx.notes?.trim() ?? ''
  const rowActions: RowAction[] = [
    ...(onEditDetails ? [{ key: 'details', ariaLabel: `Edit details for ${label}`, label: <><Pencil size={16} /> Edit details</>, onSelect: onEditDetails }] : []),
    { key: 'rule', ariaLabel: `Create rule from ${label}`, label: <><Sparkles size={16} /> Create rule</>, onSelect: onCreateRule },
    ...(splittable && splitCount === 0 && onSplit
      ? [{ key: 'split', ariaLabel: `Split ${label}`, label: <><Scissors size={16} /> Split</>, onSelect: onSplit }]
      : []),
    ...(onEditTags ? [{ key: 'tags', ariaLabel: `Tags for ${label}`, label: <><Tag size={16} /> Tags</>, onSelect: onEditTags }] : []),
    ...(hideable && onToggleHidden
      ? [{
          key: 'hide',
          ariaLabel: hidden ? `Unhide ${label}` : `Hide ${label}`,
          label: hidden ? <><Eye size={16} /> Unhide</> : <><EyeOff size={16} /> Hide from spending</>,
          onSelect: onToggleHidden,
        }]
      : []),
    { key: 'delete', ariaLabel: `Delete ${label}`, label: <><Trash2 size={16} /> Delete</>, onSelect: onDelete, danger: true },
  ]
  return (
    <tr id={`transaction-${tx.id}`} data-focused={focused ? 'true' : undefined} className={`hover:bg-gray-50 ${focused ? 'bg-indigo-50 ring-2 ring-indigo-500 ring-inset' : ''} ${isReconciling ? 'bg-amber-50/60' : ''} ${unreviewed ? 'border-l-2 border-l-amber-400' : ''} ${hidden ? 'text-gray-500 opacity-60' : ''}`}>
      <td className="px-2 py-2 align-top md:px-3">
        {reviewable && onSelect && (
          <input
            type="checkbox"
            aria-label={`Select ${label}`}
            checked={!!selected}
            onChange={onSelect}
            className="mt-1.5 h-4 w-4"
          />
        )}
      </td>
      <td className={`hidden whitespace-nowrap px-3 py-2 align-top text-gray-700 md:table-cell ${indented ? 'pl-8' : ''}`}><DateDisplay value={tx.transaction_date} /></td>
      <td className="px-2 py-2 align-top text-gray-900 max-md:wrap-anywhere md:px-3">
        {/* A phone has no Amount column: the amount sits on the name line so
            the category picker below gets the row's full width (#590). */}
        <div className={trade ? 'flex flex-wrap items-start gap-2' : 'flex items-start gap-2'}>
          <div className={trade ? 'min-w-0 flex-auto' : 'min-w-0 flex-1'}>
            <span className="font-medium">{displayName}</span>
            {unreviewed && <span className="sr-only"> (needs review)</span>}
            {isReconciling && account && (
              <Link
                to={`/accounts/${account.id}/reconciliation`}
                title="Reconciliation row — see the account's reconciliation view."
                className="ml-1.5 inline-flex items-center rounded border border-amber-200 bg-amber-50 px-1 py-px align-middle text-[10px] font-medium leading-4 text-amber-700 hover:bg-amber-100"
              >
                {tx.kind === 'opening_balance' ? 'opening balance' : 'adjustment'}
              </Link>
            )}
            {tx.pending && (
              <span
                title={PENDING_HINT}
                className="ml-1.5 inline-flex items-center rounded border border-sky-200 bg-sky-50 px-1 py-px align-middle text-[10px] font-medium leading-4 text-sky-700"
              >
                pending
              </span>
            )}
            {hidden && (
              <span
                title="You hid this transaction. It still counts toward the account balance but not spending, income or budgets."
                className="ml-1.5 inline-flex items-center rounded border border-gray-200 bg-gray-50 px-1 py-px align-middle text-[10px] font-medium leading-4 text-gray-600"
              >
                hidden
              </span>
            )}
            {note !== '' && (
              <button
                type="button"
                onClick={onEditDetails}
                title={note}
                aria-label={`Note: ${note}. Edit details for ${label}`}
                className="ml-1.5 hidden items-center md:inline-flex rounded border border-amber-200 bg-amber-50 px-1 py-px align-middle text-[10px] font-medium leading-4 text-amber-800 hover:bg-amber-100"
              >
                note
              </button>
            )}
            {movesMoney && (
              <span
                title="Transfers are not counted in spending, income or budgets."
                className="ml-1.5 inline-flex items-center rounded border border-gray-200 bg-gray-50 px-1 py-px align-middle text-[10px] font-medium leading-4 text-gray-600"
              >
                not in spending
              </span>
            )}
            {restoredAfterDelete && (
              <div className="mt-0.5 text-xs text-amber-800">
                You deleted this, then your bank sent it again. Review it, or hide it to keep it out of spending.
              </div>
            )}
            {tags.length > 0 && (
              <div className="mt-1 flex flex-wrap gap-1">
                {tags.map((name) => (
                  <button
                    key={name}
                    type="button"
                    onClick={() => onTagClick?.(name)}
                    aria-label={`Show transactions tagged ${name}`}
                    title={`Show transactions tagged ${name}`}
                    className="inline-flex max-w-full items-center gap-1 truncate rounded-full border border-violet-200 bg-violet-50 px-2 py-px text-[11px] font-medium leading-4 text-violet-800 hover:bg-violet-100"
                  >
                    <Tag size={10} aria-hidden="true" />
                    {name}
                  </button>
                ))}
              </div>
            )}
          </div>
          <div className="shrink-0 whitespace-nowrap text-right md:hidden">
            {amount}
          </div>
        </div>
        {/* Narrow screens drop the Merchant/Account/Category columns; show
            them stacked under the description instead of a squeezed table. */}
        <div className="mt-1 space-y-1.5 md:hidden">
          <div className="text-xs text-gray-500">
            <DateDisplay value={tx.transaction_date} />
            {rawDescription && (
              <> · {trade && 'Source: '}<span className="break-all" title={rawDescription}>{rawDescription}</span></>
            )}
            {showAccount && account?.name && ` · ${account.name}`}
          </div>
          {/* No hover on touch screens: spell out what the chip's tooltip says. */}
          {tx.pending && <div className="text-xs text-sky-700">{PENDING_HINT}</div>}
          {/* No hover on a phone: the note is written out (one line) and
              tapping it opens Edit details, instead of a chip (#569). */}
          {note !== '' && (
            <button
              type="button"
              onClick={onEditDetails}
              title={note}
              className="block w-full truncate text-left text-xs italic text-gray-600"
            >
              {note}
            </button>
          )}
          {/* Daily review stays inline: category, reviewed, then one menu
              for the rest, so a row stays short on a phone (#554). */}
          <div className="flex items-center gap-1.5">
            <div className="min-w-0 flex-1">{categorySelect}</div>
            {reviewable && (
              <button
                type="button"
                onClick={onToggleReviewed}
                aria-label={unreviewed ? `Mark ${label} reviewed` : `Reviewed: ${label} — tap to move back to review`}
                title={unreviewed ? 'Mark reviewed' : 'Reviewed — tap to move back to review'}
                className={`inline-flex min-h-11 min-w-11 shrink-0 items-center justify-center rounded-md border ${
                  unreviewed
                    ? 'border-emerald-300 bg-emerald-50 text-emerald-700'
                    : 'border-transparent text-emerald-600'
                }`}
              >
                <Check size={18} />
              </button>
            )}
            <RowActionsMenu label={label} actions={rowActions} />
          </div>
        </div>
      </td>
      <td className="hidden max-w-56 px-3 py-2 align-top text-xs text-gray-500 md:table-cell">
        {/* Empty when the name already is the bank string — no repeat. */}
        {rawDescription && <div className="truncate" title={rawDescription}>{rawDescription}</div>}
      </td>
      <td className="hidden whitespace-nowrap px-3 py-2 text-right align-top md:table-cell">
        {amount}
      </td>
      {showAccount && <td className="hidden px-3 py-2 align-top text-gray-700 md:table-cell">{account?.name ?? `#${tx.account_id}`}</td>}
      <td className="hidden px-3 py-2 align-top md:table-cell">{categorySelect}</td>
      <td className="hidden px-3 py-2 align-top md:table-cell">
        {/* Desktop mirrors the phone (#554): Reviewed stays inline and the
            rest share one "More actions" menu, so a row is one line of
            controls instead of six icons wrapping to two rows (#563). */}
        <div className="flex items-center justify-end gap-1">
          {reviewable && (
            <button
              type="button"
              onClick={onToggleReviewed}
              className={`inline-flex min-h-8 min-w-8 items-center justify-center rounded-md ${
                unreviewed
                  ? 'border border-emerald-300 bg-emerald-50 text-emerald-700 hover:bg-emerald-100'
                  : 'text-emerald-600 hover:bg-gray-100'
              }`}
              aria-label={unreviewed ? `Mark ${label} reviewed` : `Reviewed: ${label} — click to move back to review`}
              title={unreviewed ? 'Mark reviewed' : 'Reviewed — click to undo'}
            >
              <Check size={16} />
            </button>
          )}
          <RowActionsMenu label={label} actions={rowActions} compact />
        </div>
      </td>
    </tr>
  )
}
