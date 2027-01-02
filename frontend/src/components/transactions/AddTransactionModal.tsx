import { useState } from 'react'
import type { Account } from '../../types/account'
import type { Category } from '../../types/category'
import { type CreateTransactionInput, TRANSACTION_SOURCES, type TransactionSource } from '../../types/transaction'
import { CategoryPicker } from '../CategoryPicker'
import { ModalShell } from '../ModalShell'
import { isFixedAssetsCategory } from '../../lib/fixedAssets'
import { useFixedAssetAccounts } from '../../hooks/useFixedAssetAccounts'
import { FixedAssetSelect } from './FixedAssetSelect'
import { errMsg } from '../../lib/errors'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'
import { todayISO } from '../../lib/today'

type AddProps = {
  accounts: Account[]
  categories: Category[]
  onClose: () => void
  onSubmit: (input: CreateTransactionInput) => Promise<void>
}

export function AddTransactionModal({ accounts, categories, onClose, onSubmit }: AddProps) {
  const [accountID, setAccountID] = useState<string>(accounts[0] ? String(accounts[0].id) : '')
  const [categoryID, setCategoryID] = useState<string>('')
  const [fixedAssetID, setFixedAssetID] = useState<string>('')
  const fixedAssets = useFixedAssetAccounts()
  const fixedAssetCategory = isFixedAssetsCategory(categories, categoryID === '' ? null : Number(categoryID))
  const [amount, setAmount] = useState('0.00')
  const [description, setDescription] = useState('')
  const [merchant, setMerchant] = useState('')
  const [date, setDate] = useState(todayISO)
  const [source, setSource] = useState<TransactionSource>('manual')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async () => {
    if (!accountID) {
      setError('Account is required.')
      return
    }
    if (!amount.trim()) {
      setError('Amount is required.')
      return
    }
    if (!date) {
      setError('Date is required.')
      return
    }
    setError(null)
    setSubmitting(true)
    try {
      await onSubmit({
        account_id: Number(accountID),
        category_id: categoryID === '' ? null : Number(categoryID),
        ...(fixedAssetCategory ? { fixed_asset_account_id: fixedAssetID === '' ? null : Number(fixedAssetID) } : {}),
        amount,
        description: description.trim() || null,
        merchant_name: merchant.trim() || null,
        transaction_date: date,
        source,
      })
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <ModalShell title="Add transaction" onClose={onClose} closeDisabled={submitting}>
      <div className="sheet-body space-y-4">
        {error && <div role="alert" className="note note-error">{error}</div>}
        <Field label="Account">
          <select className={inputClass} value={accountID} onChange={(e) => setAccountID(e.target.value)}>
            <option value="">(none)</option>
            {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
          </select>
        </Field>
        <Field label="Category" plain>
          <CategoryPicker
            label="Category"
            value={categoryID}
            placeholder="Uncategorized"
            categories={categories}
            extras={[{ value: '', label: 'Uncategorized' }]}
            onChange={(value) => {
              setCategoryID(value)
              if (!isFixedAssetsCategory(categories, value === '' ? null : Number(value))) setFixedAssetID('')
            }}
          />
        </Field>
        {fixedAssetCategory && (
          <Field label="Fixed asset">
            <FixedAssetSelect
              label="Fixed asset"
              value={fixedAssetID === '' ? null : Number(fixedAssetID)}
              accounts={fixedAssets}
              onChange={(id) => setFixedAssetID(id == null ? '' : String(id))}
            />
          </Field>
        )}
        <Field label="Amount (negative = spending)">
          <input className={inputClass} value={amount} onChange={(e) => setAmount(e.target.value)} inputMode="decimal" />
        </Field>
        <Field label="Description">
          <input className={inputClass} value={description} onChange={(e) => setDescription(e.target.value)} />
        </Field>
        <Field label="Merchant">
          <input className={inputClass} value={merchant} onChange={(e) => setMerchant(e.target.value)} />
        </Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Date">
            <input type="date" className={inputClass} value={date} onChange={(e) => setDate(e.target.value)} />
          </Field>
          <Field label="Source">
            <select className={inputClass} value={source} onChange={(e) => setSource(e.target.value as TransactionSource)}>
              {TRANSACTION_SOURCES.map((s) => <option key={s} value={s}>{s}</option>)}
            </select>
          </Field>
        </div>
      </div>
      <div className="sheet-foot">
        <button type="button" onClick={onClose} className="btn">Cancel</button>
        <button
          type="button"
          onClick={submit}
          disabled={submitting}
          className="btn btn-primary"
        >
          {submitting ? 'Saving…' : 'Create'}
        </button>
      </div>
    </ModalShell>
  )
}
