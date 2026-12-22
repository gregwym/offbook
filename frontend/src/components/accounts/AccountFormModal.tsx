import { useState } from 'react'
import { Trash2 } from 'lucide-react'
import { AccountIdentityPanel } from '../AccountIdentityPanel'
import { type Account, ACCOUNT_TYPES, type AccountType, accountTypeLabel, type CreateAccountInput, type UpdateAccountInput } from '../../types/account'
import { ModalShell } from '../ModalShell'
import { errMsg } from '../../lib/errors'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'

type FormProps = {
  mode: 'create' | 'edit'
  account?: Account
  onClose: () => void
  onSubmit: (input: CreateAccountInput | UpdateAccountInput) => Promise<void>
  // Edit mode only: the account's Delete, kept out of the row (#657).
  onDelete?: () => Promise<void>
}

// Single form used for both create and edit.
export function AccountFormModal({ mode, account, onClose, onSubmit, onDelete }: FormProps) {
  const [name, setName] = useState(account?.name ?? '')
  const [institution, setInstitution] = useState(account?.institution_slug ?? '')
  const [accountType, setAccountType] = useState<AccountType>(account?.account_type ?? 'checking')
  const [currency, setCurrency] = useState(account?.currency ?? 'USD')
  const [lastFour, setLastFour] = useState(account?.last_four ?? '')
  const [isActive, setIsActive] = useState(account?.is_active ?? true)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const validate = (): string | null => {
    if (!name.trim()) return 'Name is required.'
    if (!institution.trim()) return 'Institution is required.'
    if (currency.trim().length !== 3) return 'Currency must be a 3-letter code.'
    if (lastFour && !/^\d{4}$/.test(lastFour)) return 'Last 4 must be exactly 4 digits.'
    return null
  }

  const submit = async () => {
    const v = validate()
    if (v) {
      setError(v)
      return
    }
    setError(null)
    setSubmitting(true)
    try {
      await onSubmit({
        name: name.trim(),
        institution_slug: institution.trim(),
        account_type: accountType,
        currency: currency.trim().toUpperCase(),
        last_four: lastFour.trim() === '' ? null : lastFour.trim(),
        is_active: isActive,
      })
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <ModalShell aria-label={mode === 'create' ? 'Add account' : `Edit "${account?.name}"`}>
      <div className="border-b border-gray-200 px-5 py-3 text-lg font-semibold text-gray-900">
        {mode === 'create' ? 'Add account' : `Edit "${account?.name}"`}
      </div>
      <div className="space-y-3 px-5 py-4">
        {error && <div className="rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">{error}</div>}
        <Field label="Name">
          <input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field label="Institution">
          <input className={inputClass} value={institution} onChange={(e) => setInstitution(e.target.value)} placeholder="e.g. Chase" />
        </Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Type">
            <select className={inputClass} value={accountType} onChange={(e) => setAccountType(e.target.value as AccountType)}>
              {ACCOUNT_TYPES.map((t) => (
                <option key={t} value={t}>{accountTypeLabel(t)}</option>
              ))}
            </select>
          </Field>
          <Field label="Currency">
            <input className={inputClass} value={currency} maxLength={3} onChange={(e) => setCurrency(e.target.value.toUpperCase())} />
          </Field>
        </div>
        {/* No balance field: balance is derived from positions × prices
            (ADR-0013) — to change it, record a transaction or trade. */}
        <Field label="Last 4 (optional)">
          <input className={inputClass} value={lastFour ?? ''} maxLength={4} onChange={(e) => setLastFour(e.target.value)} />
        </Field>
        <label className="flex items-center gap-2 text-sm text-gray-700">
          <input type="checkbox" checked={isActive} onChange={(e) => setIsActive(e.target.checked)} />
          Active
        </label>
        {mode === 'edit' && account && <AccountIdentityPanel accountID={account.id} />}
      </div>
      <div className="flex items-center justify-end gap-2 border-t border-gray-200 px-5 py-3">
        {onDelete && (
          <button
            type="button"
            onClick={() => {
              void onDelete().catch((err) => setError(errMsg(err)))
            }}
            disabled={submitting}
            className="mr-auto inline-flex min-h-10 items-center gap-1.5 rounded-md px-2 text-sm font-medium text-red-700 hover:bg-red-50 disabled:opacity-50"
          >
            <Trash2 size={14} aria-hidden="true" /> Delete account
          </button>
        )}
        <button type="button" onClick={onClose} className="rounded-md border border-gray-300 px-3 py-1.5 text-sm">Cancel</button>
        <button
          type="button"
          onClick={submit}
          disabled={submitting}
          className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
        >
          {submitting ? 'Saving…' : mode === 'create' ? 'Create' : 'Save'}
        </button>
      </div>
    </ModalShell>
  )
}
