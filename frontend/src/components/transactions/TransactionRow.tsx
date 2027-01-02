import { StickyNote, Tag } from 'lucide-react'
import { transactionView } from './transactionView'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { useSearchTitle } from '../../hooks/useSearchTitle'
import { categoryStripStyle } from '../../lib/categoryColor'
import { txMatchSnippets } from '../../lib/txName'
import { CategoryPicker } from '../CategoryPicker'
import { DateDisplay } from '../DateDisplay'
import { RowLink } from '../RowLink'
import { PLACE, ROW } from './rowLayout'

type RowProps = {
  tx: Transaction
  focused?: boolean
  account?: Account
  // false when the list is filtered to this one account (#675).
  showAccount: boolean
  selecting: boolean
  asset?: Asset
  categories: Category[]
  category?: Category
  selected: boolean
  // The search already applied to the results this row belongs to.
  search?: string
  onSelect: () => void
  onCategoryChange: (catID: number | null) => void
  // Offers "+ New category" in the row picker (#581/#959) when set.
  onNewCategory?: (name: string) => void
  onSplit: () => void
  onTagClick: (tag: string) => void
  onOpen: () => void
  // A household member reads a shared account's ledger without any of the
  // edit controls or the detail drawer: text only.
  readOnly?: boolean
  // A family member's row in the household list: view-only, but it opens the
  // read-only drawer.
  locked?: boolean
  // Whose transaction this is in the household view ("You" or a family member).
  owner?: string
}

// TransactionRow shows one transaction and the two edits made most often: its
// category and its selection. Everything else is in the drawer it opens.
export function TransactionRow({ tx, focused, account, showAccount, selecting, asset, categories, category, selected, search, onSelect, onCategoryChange, onNewCategory, onSplit, onTagClick, onOpen, readOnly = false, locked = false, owner }: RowProps) {
  const view = transactionView({ tx, account, asset, category })
  const { label, hidden } = view
  const accountName = account?.name ?? `#${tx.account_id}`
  const note = tx.notes?.trim()
  const selectable = (tx.kind === 'flow' || tx.kind === undefined) && !locked
  const editable = !readOnly && !locked
  const { titleRef, shownTitle } = useSearchTitle(view.name, search)
  const snippets = txMatchSnippets(tx, search, shownTitle)
  const place = selecting ? 1 : 0
  return (
    <div
      role="row"
      id={`transaction-${tx.id}`}
      data-focused={focused ? 'true' : undefined}
      className={`relative border-b border-line py-2.5 last:border-b-0 hover:bg-canvas ${ROW} ${selected || focused ? 'bg-tint' : ''} ${focused ? 'ring-2 ring-accent ring-inset' : ''}`}
    >
      <span aria-hidden="true" className="category-strip" style={categoryStripStyle(view.splits > 0 ? null : category?.color)} />
      {selecting && (
        <span role="cell" className="relative z-1 flex w-4 @max-2xl:col-start-1 @max-2xl:row-start-1">
          {selectable && (
            <input
              type="checkbox"
              aria-label={`Select ${label}`}
              checked={selected}
              onChange={onSelect}
            />
          )}
        </span>
      )}
      <div role="cell" className={`flex min-w-0 items-center gap-3 ${PLACE.name[place]} ${hidden ? 'opacity-60' : ''}`}>
        <div className="min-w-0 flex-1">
          <div ref={titleRef} className="truncate font-semibold text-ink">{view.name}</div>
          {snippets.map((snippet) => (
            <div key={snippet} data-search-match className="mt-0.5 truncate text-xs font-medium text-accent" title={snippet}>{snippet}</div>
          ))}
          <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs text-sub">
            <DateDisplay value={tx.transaction_date} />
            {showAccount && <span className="inline min-w-0 wrap-anywhere @4xl:hidden" title={accountName}>· {accountName}</span>}
            {owner && <span className="inline min-w-0 wrap-anywhere">· {owner}</span>}
            {view.flags.map((flag) => <span key={flag.text} className={`badge ${flag.look}`}>{flag.text}</span>)}
            {note && <span className="inline-flex text-warn" title={note}><StickyNote size={13} aria-hidden="true" /><span className="sr-only">Note: {note}</span></span>}
            {(tx.tags ?? []).map((name) => !editable ? (
              <span key={name} className="badge badge-accent relative z-1 max-w-full">
                <Tag size={10} aria-hidden="true" className="shrink-0" />
                <span className="truncate">{name}</span>
              </span>
            ) : (
              <button
                key={name}
                type="button"
                onClick={() => onTagClick(name)}
                aria-label={`Show transactions tagged ${name}`}
                title={`Show transactions tagged ${name}`}
                className="badge badge-accent relative z-1 max-w-full hover:underline"
              >
                <Tag size={10} aria-hidden="true" className="shrink-0" />
                <span className="truncate">{name}</span>
              </button>
            ))}
          </div>
          {view.restored && <div className="mt-0.5 text-xs text-warn">{view.restored}</div>}
        </div>
      </div>
      <div role="cell" className={`relative z-1 min-w-0 has-[[role=listbox]]:z-20 ${PLACE.category[place]}`}>
        {!editable ? (
          <span className="text-xs text-sub">
            {view.splits > 0 ? `Split · ${view.splits} categories` : category?.name ?? 'Uncategorized'}
          </span>
        ) : view.splits > 0 ? (
          <button
            type="button"
            onClick={onSplit}
            aria-label={view.stale ? `Re-split ${label}: amount changed` : `Edit split for ${label}`}
            className={`btn btn-sm ${view.stale ? 'text-warn' : 'btn-tint'}`}
          >
            {view.stale ? 'Amount changed · re-split' : `Split · ${view.splits} categories`}
          </button>
        ) : (
          <CategoryPicker
            look="row"
            label={`Category for ${label}`}
            value={category ? String(category.id) : ''}
            placeholder="Uncategorized"
            categories={categories}
            extras={[{ value: '', label: 'Uncategorized' }]}
            onChange={(value) => onCategoryChange(value === '' ? null : Number(value))}
            onNew={onNewCategory}
          />
        )}
      </div>
      {showAccount && <span role="cell" title={accountName} className="hidden truncate text-sub @4xl:block">{accountName}</span>}
      <span role="cell" className={`text-right font-semibold ${PLACE.amount[place]} ${hidden ? 'opacity-60' : ''}`}>{view.amount}</span>
      {/* The press area is the whole row; the category, the tags and the checkbox lie above it. */}
      {!readOnly && (
        <span role="cell" className={`flex justify-end @max-2xl:-ml-2 @max-2xl:-mr-1.5 @max-2xl:w-6 ${PLACE.details[place]}`}>
          <RowLink wide onOpen={onOpen} label={`Open ${label}`} />
        </span>
      )}
    </div>
  )
}
