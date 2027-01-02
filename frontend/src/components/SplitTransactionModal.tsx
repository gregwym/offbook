// SplitTransactionModal allocates one flow transaction across categories
// (#438). Users type positive amounts; the parent's sign is applied on save,
// so the lines always sum exactly to the transaction. Save is blocked until
// the remaining balance is exactly zero. In a new split the last part tracks
// the remainder (#506) until the user types into it, so a two-way split needs
// one number; saved splits are never rewritten on open.
import { X } from 'lucide-react'
import { useState } from 'react'
import { replaceTransactionSplits } from '../api/transactions'
import { useAuthStore } from '../store/authStore'
import { useCategoriesStore } from '../store/categoriesStore'
import type { Category } from '../types/category'
import type { Transaction } from '../types/transaction'
import { absDecimal, addDecimal, subDecimal } from '../lib/decimal'
import { isFixedAssetsCategory } from '../lib/fixedAssets'
import { useFixedAssetAccounts } from '../hooks/useFixedAssetAccounts'
import { AmountDisplay } from './AmountDisplay'
import { CategoryPicker } from './CategoryPicker'
import { FixedAssetSelect } from './transactions/FixedAssetSelect'
import { ModalShell } from './ModalShell'
import { NewCategoryDialog } from './NewCategoryDialog'

type Line = { category: string; amount: string; fixedAsset: string }

// asInput pads a computed decimal to at least two places so prefilled parts
// read like typed money ("30.00", not "30"); longer fractions stay exact.
function asInput(d: string): string {
  const [i, f = ''] = d.split('.')
  return f.length >= 2 ? d : `${i}.${f.padEnd(2, '0')}`
}

type Props = {
  tx: Transaction
  currency: string
  categories: Category[]
  onClose: () => void
  onSaved: () => void
}

export function SplitTransactionModal({ tx, currency, categories, onClose, onSaved }: Props) {
  const total = absDecimal(tx.amount)
  const negative = tx.amount.trim().startsWith('-')
  const [lines, setLines] = useState<Line[]>(() =>
    tx.splits && tx.splits.length >= 2
      ? tx.splits.map((s) => ({
          category: s.category_id ? String(s.category_id) : '',
          amount: absDecimal(s.amount),
          fixedAsset: s.fixed_asset_account_id != null ? String(s.fixed_asset_account_id) : '',
        }))
      : [
          {
            category: tx.category_id ? String(tx.category_id) : '',
            amount: asInput(total),
            fixedAsset: tx.fixed_asset_account_id != null ? String(tx.fixed_asset_account_id) : '',
          },
          { category: '', amount: '', fixedAsset: '' },
        ],
  )
  // Auto-fill the last part only for a fresh split; stops once the user edits
  // the last amount or changes the number of parts.
  const [autoLast, setAutoLast] = useState(!(tx.splits && tx.splits.length >= 2))
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [adding, setAdding] = useState<{ index: number, name: string } | null>(null)
  const storeCategories = useCategoriesStore((s) => s.categories)
  const canManageCategories = useAuthStore((s) => s.user?.is_admin === true)
  const fixedAssets = useFixedAssetAccounts()
  const known = new Set(categories.map((c) => c.id))
  const extraCategories = storeCategories.filter((c) => !known.has(c.id))
  const pickerCategories = extraCategories.length ? [...categories, ...extraCategories] : categories

  const sum = lines.reduce((acc, l) => addDecimal(acc, l.amount.trim() || '0'), '0')
  const remaining = subDecimal(total, sum)
  const balanced = remaining === '0'
  const valid = balanced && lines.length >= 2 && lines.every((l) => /^\d*\.?\d+$/.test(l.amount.trim()) && absDecimal(l.amount) !== '0')
  const incomplete = balanced && !valid
  const label = tx.description ?? tx.merchant_name ?? 'transaction'

  const update = (i: number, patch: Partial<Line>) => {
    const last = lines.length - 1
    if (i === last && patch.amount !== undefined) setAutoLast(false)
    setLines((ls) => {
      const next = ls.map((l, j) => {
        if (j !== i) return l
        const line = { ...l, ...patch }
        if (patch.category !== undefined && !(patch.category !== '' && isFixedAssetsCategory(pickerCategories, Number(patch.category)))) {
          line.fixedAsset = ''
        }
        return line
      })
      if (!autoLast || i === last || patch.amount === undefined) return next
      const others = next.slice(0, last).reduce((acc, l) => addDecimal(acc, l.amount.trim() || '0'), '0')
      const rest = subDecimal(total, others)
      return next.map((l, j) => (j === last ? { ...l, amount: rest.startsWith('-') || rest === '0' ? '' : asInput(rest) } : l))
    })
  }

  const save = async (clear: boolean) => {
    setError(null)
    setSaving(true)
    try {
      await replaceTransactionSplits(
        tx.id,
        clear
          ? []
          : lines.map((l) => {
              const categoryID = l.category ? Number(l.category) : null
              return {
                category_id: categoryID,
                amount: (negative ? '-' : '') + absDecimal(l.amount),
                ...(isFixedAssetsCategory(pickerCategories, categoryID)
                  ? { fixed_asset_account_id: l.fixedAsset === '' ? null : Number(l.fixedAsset) }
                  : {}),
              }
            }),
      )
      onSaved()
      onClose()
    } catch (err) {
      const r = (err as { response?: { data?: { error?: string } } }).response
      setError(r?.data?.error ?? (err instanceof Error ? err.message : 'Could not save the split. Try again.'))
    } finally {
      setSaving(false)
    }
  }

  return <>
    <ModalShell
      title="Split transaction"
      aria-label={`Split ${label}`}
      sub={<>{label} · <AmountDisplay amount={tx.amount} currency={currency} inflow /></>}
      onClose={onClose}
      closeDisabled={saving}
    >
      <div className="sheet-body space-y-3">
        {tx.splits_need_attention && (
          <p role="alert" className="note note-warn">
            The bank changed this amount, so your earlier split no longer adds up. Until you re-split it,
            reports count the full amount under the transaction&apos;s own category.
          </p>
        )}
        {lines.map((l, i) => (
          <div key={i} className="space-y-2">
            <div className="flex items-center gap-2">
              <div className="min-w-0 flex-1">
                <CategoryPicker
                  label={`Category for part ${i + 1}`}
                  value={l.category}
                  placeholder="Uncategorized"
                  categories={pickerCategories}
                  extras={[{ value: '', label: 'Uncategorized' }]}
                  disabled={saving}
                  onChange={(value) => update(i, { category: value })}
                  onNew={canManageCategories ? (name) => setAdding({ index: i, name }) : undefined}
                />
              </div>
              <input
                aria-label={`Amount for part ${i + 1}`}
                inputMode="decimal"
                value={l.amount}
                onChange={(e) => update(i, { amount: e.target.value })}
                className="input w-28 text-right"
                placeholder="0.00"
              />
              <button
                type="button"
                aria-label={`Remove part ${i + 1}`}
                disabled={lines.length <= 2}
                onClick={() => { setAutoLast(false); setLines((ls) => ls.filter((_, j) => j !== i)) }}
                className="icon-btn"
              >
                <X size={16} />
              </button>
            </div>
            {l.category !== '' && isFixedAssetsCategory(pickerCategories, Number(l.category)) && (
              <div className="flex items-center gap-2 pl-1">
                <span className="field-label shrink-0">Fixed asset</span>
                <FixedAssetSelect
                  label={`Fixed asset for part ${i + 1}`}
                  value={l.fixedAsset === '' ? null : Number(l.fixedAsset)}
                  accounts={fixedAssets}
                  disabled={saving}
                  onChange={(id) => update(i, { fixedAsset: id == null ? '' : String(id) })}
                  className="min-w-0 flex-1"
                />
              </div>
            )}
          </div>
        ))}
        <button
          type="button"
          onClick={() => { setAutoLast(false); setLines((ls) => [...ls, { category: '', amount: remaining.startsWith('-') ? '' : remaining === '0' ? '' : asInput(remaining), fixedAsset: '' }]) }}
          className="link min-h-9 text-sm"
        >
          + Add part
        </button>
        <div role="status" className={`note ${valid ? 'note-ok' : 'note-warn'}`}>
          {valid ? (
            'Fully allocated.'
          ) : incomplete ? (
            'Move part of the amount into each line — every part needs a non-zero amount.'
          ) : remaining.startsWith('-') ? (
            <>Over-allocated by <AmountDisplay amount={remaining.slice(1)} currency={currency} />.</>
          ) : (
            <><AmountDisplay amount={remaining} currency={currency} /> left to allocate.</>
          )}
        </div>
        {error && <div role="alert" className="note note-error">{error}</div>}
      </div>
      <div className="sheet-foot">
        {tx.splits && tx.splits.length > 0 && (
          <button type="button" disabled={saving} onClick={() => void save(true)} className="btn btn-ghost btn-quiet-danger mr-auto">
            Remove split
          </button>
        )}
        <button type="button" onClick={onClose} className="btn">Cancel</button>
        <button
          type="button"
          disabled={!valid || saving}
          onClick={() => void save(false)}
          className="btn btn-primary"
        >
          {saving ? 'Saving…' : 'Save split'}
        </button>
      </div>
    </ModalShell>
    {canManageCategories && adding && <NewCategoryDialog
      initialName={adding.name}
      onCreated={(c) => {
        const index = adding.index
        setAdding(null)
        update(index, { category: String(c.id) })
      }}
      onCancel={() => setAdding(null)}
    />}
  </>
}
