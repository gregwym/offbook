import { useEffect, useState } from 'react'
import { Trash2 } from 'lucide-react'
import { AccountIdentityPanel } from '../AccountIdentityPanel'
import { listHiddenAccounts } from '../../api/accounts'
import { useAccountsStore } from '../../store/accountsStore'
import { type Account, ACCOUNT_TYPES, type AccountType, accountTypeLabel, type CreateAccountInput, type UpdateAccountInput } from '../../types/account'
import { ModalShell } from '../ModalShell'
import { errMsg } from '../../lib/errors'
import { ledgerFromEntry } from '../../lib/liabilityEntry'
import { todayISO } from '../../lib/today'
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

const DECIMAL = /^-?\d+(\.\d+)?$/

// Single form used for both create and edit.
export function AccountFormModal({ mode, account, onClose, onSubmit, onDelete }: FormProps) {
  const [name, setName] = useState(account?.name ?? '')
  const [institution, setInstitution] = useState(account?.institution_slug ?? '')
  const [accountType, setAccountType] = useState<AccountType>(account?.account_type ?? 'checking')
  const [currency, setCurrency] = useState(account?.currency ?? 'USD')
  const [lastFour, setLastFour] = useState(account?.last_four ?? '')
  const [taxTreatment, setTaxTreatment] = useState(account?.tax_treatment ?? 'taxable')
  const linkedID = account?.fixed_asset_account_id ?? null
  // '' follows the name for an old loan with no choice yet; 'false' is an
  // asset not added here; 'true' is no asset at all; a number is an asset.
  const [assetChoice, setAssetChoice] = useState(linkedID != null ? String(linkedID) : account?.unsecured === true ? 'true' : account?.unsecured === false ? 'false' : '')
  const [balance, setBalance] = useState('0')
  const [asOf, setAsOf] = useState(todayISO())
  const [hiddenLinked, setHiddenLinked] = useState<{ id: number; name: string } | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const accounts = useAccountsStore((s) => s.accounts)
  const loaded = useAccountsStore((s) => s.loaded)
  const fetchAccounts = useAccountsStore((s) => s.fetch)
  const fixedAssets = accounts.filter((a) => a.account_type === 'fixed_asset')
  const fixedAssetType = accountType === 'fixed_asset'
  const linkedMissing = accountType === 'loan' && linkedID != null && !fixedAssets.some((a) => a.id === linkedID)

  useEffect(() => {
    if (!loaded) void fetchAccounts()
  }, [loaded, fetchAccounts])

  // A linked asset the owner hid is not in the active list, but the loan
  // settings still need to show what it points to (#1243).
  useEffect(() => {
    if (!linkedMissing || linkedID == null) return
    let live = true
    void listHiddenAccounts().then((hidden) => {
      if (!live) return
      const found = hidden.find((a) => a.id === linkedID && a.account_type === 'fixed_asset')
      if (found) setHiddenLinked({ id: found.id, name: found.name })
    }).catch(() => { /* the link is still shown by id */ })
    return () => { live = false }
  }, [linkedMissing, linkedID])

  const validate = (): string | null => {
    if (!name.trim()) return 'Name is required.'
    if (!fixedAssetType && !institution.trim()) return 'Institution is required.'
    if (currency.trim().length !== 3) return 'Currency must be a 3-letter code.'
    if (lastFour && !/^\d{4}$/.test(lastFour)) return 'Last 4 must be exactly 4 digits.'
    if (mode === 'create' && fixedAssetType) {
      const value = balance.replace(/[,\s$]/g, '')
      if (!DECIMAL.test(value)) return 'Enter the value as a number, e.g. 500000.'
      if (!asOf) return 'Pick the date the value is from.'
      if (asOf > todayISO()) return 'The date can’t be in the future.'
    }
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
      const input: CreateAccountInput = {
        name: name.trim(),
        institution_slug: institution.trim(),
        account_type: accountType,
        currency: currency.trim().toUpperCase(),
        last_four: lastFour.trim() === '' ? null : lastFour.trim(),
        ...(accountType === 'investment' || accountType === 'crypto' ? { tax_treatment: taxTreatment } : {}),
      }
      if (accountType === 'loan') {
        if (assetChoice === 'true') {
          input.unsecured = true
          input.fixed_asset_account_id = null
        } else if (assetChoice === 'false') {
          input.unsecured = false
          input.fixed_asset_account_id = null
        } else if (/^\d+$/.test(assetChoice)) {
          input.unsecured = false
          input.fixed_asset_account_id = Number(assetChoice)
        }
      }
      if (mode === 'create' && fixedAssetType) {
        const value = balance.replace(/[,\s$]/g, '')
        input.balance = ledgerFromEntry(accountType, value)
        input.balance_as_of = asOf
      }
      await onSubmit(input)
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  const hiddenName = linkedMissing
    ? `${hiddenLinked?.name ?? `Asset #${linkedID}`}${hiddenLinked ? ' (hidden)' : ''}`
    : null

  return (
    <ModalShell title={mode === 'create' ? 'Add account' : `Edit "${account?.name}"`} onClose={onClose} closeDisabled={submitting}>
      <div className="sheet-body space-y-4">
        {error && <div role="alert" className="note note-error">{error}</div>}
        <Field label="Name">
          <input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} placeholder={fixedAssetType ? 'e.g. Home' : undefined} />
        </Field>
        <Field label={fixedAssetType ? 'Institution (optional)' : 'Institution'}>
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
        {mode === 'create' && fixedAssetType && (
          <>
            <Field label="Current value (optional)">
              <input className={inputClass} value={balance} onChange={(e) => setBalance(e.target.value)} inputMode="decimal" placeholder="0" />
            </Field>
            <Field label="As of">
              <input type="date" className={inputClass} value={asOf} max={todayISO()} onChange={(e) => setAsOf(e.target.value)} />
            </Field>
          </>
        )}
        {/* No balance field: balance is derived from positions × prices
            (ADR-0013) — to change it, record a transaction or trade. */}
        {!fixedAssetType && (
          <Field label="Last 4 (optional)">
            <input className={inputClass} value={lastFour ?? ''} maxLength={4} onChange={(e) => setLastFour(e.target.value)} />
          </Field>
        )}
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
            <select className={inputClass} value={assetChoice} onChange={(e) => setAssetChoice(e.target.value)}>
              {mode === 'edit' && account?.unsecured == null && linkedID == null && <option value="">Go by the name</option>}
              {fixedAssets.map((a) => <option key={a.id} value={String(a.id)}>{a.name}</option>)}
              {linkedMissing && linkedID != null && <option value={String(linkedID)}>{hiddenName}</option>}
              <option value="false">A home, car or other asset not added here</option>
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
