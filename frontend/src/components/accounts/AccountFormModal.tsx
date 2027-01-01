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
  onDelete?: () => void
}

// Single form used for both create and edit.
export function AccountFormModal({ mode, account, onClose, onSubmit, onDelete }: FormProps) {
  const [name, setName] = useState(account?.name ?? '')
  const [institution, setInstitution] = useState(account?.institution_slug ?? '')
  const [accountType, setAccountType] = useState<AccountType>(account?.account_type ?? 'checking')
  const [currency, setCurrency] = useState(account?.currency ?? 'USD')
  const [lastFour, setLastFour] = useState(account?.last_four ?? '')
  const [taxTreatment, setTaxTreatment] = useState(account?.tax_treatment ?? 'taxable')
  const [unsecured, setUnsecured] = useState(account?.unsecured)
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
        ...(accountType === 'investment' || accountType === 'crypto' ? { tax_treatment: taxTreatment } : {}),
        ...(accountType === 'loan' && unsecured != null ? { unsecured } : {}),
      })
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <ModalShell title={mode === 'create' ? 'Add account' : `Edit "${account?.name}"`} onClose={onClose} closeDisabled={submitting}>
      <div className="sheet-body space-y-4">
        {error && <div role="alert" className="note note-error">{error}</div>}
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
        {(accountType === 'investment' || accountType === 'crypto') && (
          <Field label="Tax">
            <select className={inputClass} value={taxTreatment} onChange={(e) => setTaxTreatment(e.target.value as typeof taxTreatment)}>
              <option value="taxable">Taxable</option>
              <option value="taxed_on_withdrawal">Taxed on withdrawal</option>
              <option value="tax_free">Tax-free</option>
            </select>
            <p className="mt-1 text-xs text-sub">Taxed on withdrawal: 401(k), traditional IRA. Tax-free: Roth, HSA.</p>
          </Field>
        )}
        {accountType === 'loan' && (
          <Field
            label="What the loan paid for"
            after={<p className="mt-1 text-xs text-sub">In Cash Flow, principal you pay goes into fixed assets, or counts as debt repayment when there is no asset.</p>}
          >
            <select className={inputClass} value={unsecured == null ? '' : String(unsecured)} onChange={(e) => setUnsecured(e.target.value === 'true')}>
              {unsecured == null && <option value="">Go by the name</option>}
              <option value="false">A home, car or other asset</option>
              <option value="true">No asset, such as a student loan</option>
            </select>
          </Field>
        )}
        {mode === 'edit' && account && <AccountIdentityPanel accountID={account.id} />}
      </div>
      <div className="sheet-foot">
        {onDelete && (
          <button
            type="button"
            onClick={onDelete}
            disabled={submitting}
            className="btn btn-ghost btn-quiet-danger mr-auto shrink-0 grow-0! basis-auto!"
          >
            <Trash2 size={14} aria-hidden="true" /> Delete account
          </button>
        )}
        <button type="button" onClick={onClose} className="btn">Cancel</button>
        <button
          type="button"
          onClick={submit}
          disabled={submitting}
          className="btn btn-primary"
        >
          {submitting ? 'Saving…' : mode === 'create' ? 'Create' : 'Save'}
        </button>
      </div>
    </ModalShell>
  )
}
