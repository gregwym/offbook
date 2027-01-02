import { Eye, EyeOff, FileText, ListChecks, Pencil, Split, Tag, Trash2 } from 'lucide-react'
import { Link } from 'react-router-dom'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { isFixedAssetsCategory } from '../../lib/fixedAssets'
import { useFixedAssetAccounts } from '../../hooks/useFixedAssetAccounts'
import { ActionRow } from '../ActionRow'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryIcon } from '../CategoryIcon'
import { CategoryPicker } from '../CategoryPicker'
import { DateDisplay } from '../DateDisplay'
import { DetailLine } from '../DetailLine'
import { ModalShell } from '../ModalShell'
import { EditNote, type EditNoteProps } from './EditNote'
import { FixedAssetSelect } from './FixedAssetSelect'
import { transactionView } from './transactionView'

const SOURCES: Record<Transaction['source'], string> = { manual: 'Added by hand', plaid: 'Bank connection', csv: 'CSV file', pdf: 'PDF statement' }

// TransactionDrawer is everything about one transaction, and what can be done
// with it.
export function TransactionDrawer({ tx, error, note, account, asset, categories, category, categoryByID, onCategoryChange, onNewCategory, onFixedAssetChange, onSplit, onEdit, onRecords, onCreateRule, onToggleHidden, onTagClick, onDelete, onClose, readOnly = false, readOnlyFixedAssets = [], canCreateRule = true }: {
  tx: Transaction
  // Why the last change here was not saved.
  error: string | null
  // What the last change here did to other transactions.
  note?: EditNoteProps | null
  account?: Account
  asset?: Asset
  categories: Category[]
  category?: Category
  categoryByID: Map<number, Category>
  onCategoryChange: (catID: number | null) => void
  onNewCategory?: (name: string) => void
  onFixedAssetChange: (assetID: number | null) => void
  onSplit: () => void
  onEdit: () => void
  onRecords: () => void
  onCreateRule: () => void
  onToggleHidden: () => void
  onTagClick: (tag: string) => void
  onDelete: () => void
  onClose: () => void
  // A family member's transaction: everything is readable and nothing edits.
  readOnly?: boolean
  // The fixed asset accounts the household view may name, for a read-only
  // payment or split line. An id absent from this list reads "Not added here".
  readOnlyFixedAssets?: Account[]
  // Rules stay in the personal book.
  canCreateRule?: boolean
}) {
  const view = transactionView({ tx, account, asset, category })
  const { label } = view
  const fixedAssets = useFixedAssetAccounts()
  const fixedAssetCategory = !view.splits && view.flow && isFixedAssetsCategory(categories, tx.category_id)
  const tags = tx.tags ?? []
  const notes = tx.notes?.trim()
  const fixedAssetName = (id: number | null | undefined) => {
    if (id == null) return 'Not added here'
    return readOnlyFixedAssets.find((a) => a.id === id)?.name ?? 'Not added here'
  }
  return (
    <ModalShell
      title={<span className="flex items-center gap-3"><CategoryIcon category={category} size={42} /><span className="min-w-0">{view.name}</span></span>}
      aria-label={`Transaction ${label}`}
      dismissable
      onClose={onClose}
    >
      <div className="sheet-body">
        {error && <p role="alert" className="note note-error mb-4">{error}</p>}
        <div className="text-[1.75rem] font-semibold leading-tight tracking-[-0.04em] text-ink">{view.amount}</div>
        <div className="mt-1 text-sub"><DateDisplay value={tx.transaction_date} />{view.flow && !tx.pending && ' · Posted'}</div>
        {(view.flags.length > 0 || view.restored) && (
          <div className="mt-4 space-y-2">
            {view.restored && <p className="note note-warn">{view.restored}</p>}
            {view.flags.map((flag) => (
              <p key={flag.text} className="note"><strong className="font-semibold text-ink">{flag.text}.</strong> {flag.why}
                {view.reconciling && account && <> <Link to={`/accounts/${account.id}/reconciliation`} className="link">Reconciliation</Link></>}
              </p>
            ))}
          </div>
        )}

        <div className="mt-5">
          {view.splits > 0 ? (
            <section aria-label="Split" className="inset">
              {view.stale && <p className="mb-2 text-sm text-warn">The bank changed the amount after you split it. Until you split it again, it counts as one transaction.</p>}
              <ul className="divide-y divide-line">
                {tx.splits?.map((part) => (
                  <li key={part.id} className="flex justify-between gap-4 py-2">
                    <span className="min-w-0">
                      <span className="block font-medium text-ink">{categoryByID.get(part.category_id ?? 0)?.name ?? 'Uncategorized'}</span>
                      {isFixedAssetsCategory(categories, part.category_id) && (
                        <span className="block text-xs text-sub">Fixed asset: {fixedAssetName(part.fixed_asset_account_id)}</span>
                      )}
                      {part.note && <span className="block text-xs text-sub">{part.note}</span>}
                    </span>
                    <AmountDisplay amount={part.amount} currency={asset?.symbol ?? account?.currency} inflow />
                  </li>
                ))}
              </ul>
            </section>
          ) : readOnly ? (
            <>
              <div className="field-label mb-1.5">Category</div>
              <div className="text-sm text-ink">{category?.name ?? 'Uncategorized'}</div>
              {fixedAssetCategory && (
                <div className="mt-3">
                  <div className="field-label mb-1.5">Fixed asset</div>
                  <div className="text-sm text-ink">{fixedAssetName(tx.fixed_asset_account_id)}</div>
                </div>
              )}
            </>
          ) : (
            <>
              <div className="field-label mb-1.5">Category</div>
              <CategoryPicker
                label={`Category for ${label}`}
                value={category ? String(category.id) : ''}
                placeholder="Uncategorized"
                categories={categories}
                extras={[{ value: '', label: 'Uncategorized' }]}
                onChange={(value) => onCategoryChange(value === '' ? null : Number(value))}
                onNew={onNewCategory}
              />
              {fixedAssetCategory && (
                <div className="mt-3">
                  <div className="field-label mb-1.5">Fixed asset</div>
                  <FixedAssetSelect
                    label={`Fixed asset for ${label}`}
                    value={tx.fixed_asset_account_id ?? null}
                    accounts={fixedAssets}
                    onChange={onFixedAssetChange}
                  />
                </div>
              )}
              {note && <div className="mt-2"><EditNote {...note} /></div>}
            </>
          )}
        </div>

        <dl className="mt-4 divide-y divide-line border-y border-line">
          <DetailLine label="Account">{account?.name ?? `#${tx.account_id}`}</DetailLine>
          {tx.paid_through && <DetailLine label="Paid through">{tx.paid_through}</DetailLine>}
          {tx.description && <DetailLine label={tx.source === 'manual' ? 'Description' : 'Bank description'}>{tx.description}</DetailLine>}
          {tags.length > 0 && (
            <DetailLine label="Tags">
              <span className="flex flex-wrap justify-end gap-1.5">
                {tags.map((name) => readOnly ? (
                  <span key={name} className="badge badge-accent"><Tag size={11} aria-hidden="true" />{name}</span>
                ) : (
                  <button key={name} type="button" onClick={() => onTagClick(name)} aria-label={`Show transactions tagged ${name}`} className="badge badge-accent hover:underline">
                    <Tag size={11} aria-hidden="true" />{name}
                  </button>
                ))}
              </span>
            </DetailLine>
          )}
          {notes && <DetailLine label="Notes"><span className="whitespace-pre-line">{notes}</span></DetailLine>}
        </dl>

        {!readOnly && (
          <>
            <div className="mt-2">
              <ActionRow icon={FileText} title={SOURCES[tx.source]} sub="Original records" label={`Original records for ${label}`} onClick={onRecords} />
              <ActionRow icon={Pencil} title="Edit details" sub="Merchant, notes and tags" label={`Edit details for ${label}`} onClick={onEdit} />
              {view.flow && <ActionRow icon={Split} title={view.splits > 0 ? 'Edit split' : 'Split'} sub={view.splits > 0 ? undefined : 'Divide it between categories'} label={view.splits > 0 ? `Edit split for ${label}` : `Split ${label}`} onClick={onSplit} />}
              {canCreateRule && <ActionRow icon={ListChecks} title="Create rule" sub="File the next ones the same way" label={`Create rule from ${label}`} onClick={onCreateRule} />}
              {view.hideable && <ActionRow icon={view.hidden ? Eye : EyeOff} title={view.hidden ? 'Unhide' : 'Hide from spending'} label={`${view.hidden ? 'Unhide' : 'Hide'} ${label}`} onClick={onToggleHidden} />}
            </div>
            <button type="button" onClick={onDelete} aria-label={`Delete ${label}`} className="btn btn-ghost btn-quiet-danger mt-3 -ml-2">
              <Trash2 size={16} /> Delete {tx.kind === 'trade_leg' ? 'trade' : 'transaction'}
            </button>
          </>
        )}
        {readOnly && (
          <p className="mt-4 text-xs text-sub">Read-only · This transaction belongs to another household member.</p>
        )}
      </div>
    </ModalShell>
  )
}
