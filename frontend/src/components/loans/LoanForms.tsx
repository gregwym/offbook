import { type FormEvent, useEffect, useRef, useState } from 'react'
import { Field } from '../Field'
import { cleanNumber } from './loanFormat'
import type { LoanPaymentData, LoanPaymentInput, LoanTermData, LoanTermInput } from '../../types/loan'

// A form opened from a button far above or below the fold brings its first
// field into view and focuses it, so the press always shows its effect.
function useRevealFirstField() {
  const ref = useRef<HTMLInputElement>(null)
  useEffect(() => {
    const field = ref.current
    if (!field) return
    field.scrollIntoView?.({ block: 'center' })
    field.focus({ preventScroll: true })
  }, [])
  return ref
}

export function TermForm({ initial, onSave, onCancel, busy, error }: {
  initial?: LoanTermData
  onSave: (input: LoanTermInput) => void
  onCancel: () => void
  busy: boolean
  error: string | null
}) {
  const [form, setForm] = useState({
    effective_on: initial?.effective_on ?? '',
    rate: initial?.rate ?? '',
    rate_type: initial?.rate_type ?? '',
    rate_changes_on: initial?.rate_changes_on ?? '',
    principal_and_interest: initial?.principal_and_interest ?? '',
    escrow: initial?.escrow ?? '',
    matures_on: initial?.matures_on ?? '',
    interest_only_until: initial?.interest_only_until ?? '',
    opened_on: initial?.opened_on ?? '',
    original_amount: initial?.original_amount ?? '',
    credit_limit: initial?.credit_limit ?? '',
    escrow_balance: initial?.escrow_balance ?? '',
  })
  const firstField = useRevealFirstField()
  const set = (key: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [key]: e.target.value })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const input: LoanTermInput = {
      effective_on: form.effective_on,
      rate: cleanNumber(form.rate),
      rate_type: form.rate_type || null,
      rate_changes_on: form.rate_changes_on || null,
      principal_and_interest: cleanNumber(form.principal_and_interest),
      escrow: cleanNumber(form.escrow),
      matures_on: form.matures_on || null,
      interest_only_until: form.interest_only_until || null,
      opened_on: form.opened_on || null,
      original_amount: cleanNumber(form.original_amount),
      credit_limit: cleanNumber(form.credit_limit),
      escrow_balance: cleanNumber(form.escrow_balance),
    }
    onSave(input)
  }
  return (
    <form onSubmit={submit} className="inset space-y-3">
      <p className="text-sm font-medium text-ink">{initial ? 'Correct a term' : 'Add a term'}</p>
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        <Field label="Effective date">
          <input ref={firstField} type="date" required value={form.effective_on} onChange={set('effective_on')} className="input w-full" />
        </Field>
        <Field label="Interest rate (%)">
          <input inputMode="decimal" value={form.rate} onChange={set('rate')} className="input w-full" placeholder="6.0" />
        </Field>
        <Field label="Rate type">
          <select value={form.rate_type} onChange={set('rate_type')} className="input w-full">
            <option value="">Not set</option>
            <option value="fixed">Fixed</option>
            <option value="variable">Variable</option>
          </select>
        </Field>
        <Field label="Next rate change">
          <input type="date" value={form.rate_changes_on} onChange={set('rate_changes_on')} className="input w-full" />
        </Field>
        <Field label="Monthly principal & interest" after={<span className="mt-1 block text-xs text-sub">Principal and interest only — not taxes, insurance or escrow.</span>}>
          <input inputMode="decimal" value={form.principal_and_interest} onChange={set('principal_and_interest')} className="input w-full" />
        </Field>
        <Field label="Monthly escrow">
          <input inputMode="decimal" value={form.escrow} onChange={set('escrow')} className="input w-full" />
        </Field>
        <Field label="Maturity date">
          <input type="date" value={form.matures_on} onChange={set('matures_on')} className="input w-full" />
        </Field>
        <Field label="Interest-only until">
          <input type="date" value={form.interest_only_until} onChange={set('interest_only_until')} className="input w-full" />
        </Field>
        <Field label="Loan date">
          <input type="date" value={form.opened_on} onChange={set('opened_on')} className="input w-full" />
        </Field>
        <Field label="Original amount">
          <input inputMode="decimal" value={form.original_amount} onChange={set('original_amount')} className="input w-full" />
        </Field>
        <Field label="Credit limit">
          <input inputMode="decimal" value={form.credit_limit} onChange={set('credit_limit')} className="input w-full" />
        </Field>
        <Field label="Escrow balance">
          <input inputMode="decimal" value={form.escrow_balance} onChange={set('escrow_balance')} className="input w-full" />
        </Field>
      </div>
      <p className="text-xs text-sub">Leave a field blank when it is unknown. A manual term on a day wins over a statement on the same day.</p>
      {error && <p role="alert" className="note note-error">{error}</p>}
      <div className="flex flex-wrap gap-2">
        <button type="submit" className="btn btn-primary" disabled={busy || !form.effective_on}>{busy ? 'Saving…' : 'Save term'}</button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>Cancel</button>
      </div>
    </form>
  )
}

export function PaymentForm({ initial, onSave, onCancel, busy, error }: {
  initial?: LoanPaymentData
  onSave: (input: LoanPaymentInput) => void
  onCancel: () => void
  busy: boolean
  error: string | null
}) {
  const [form, setForm] = useState({
    date: initial?.date ?? '',
    total: initial?.total ?? '',
    principal: initial?.principal ?? '',
    interest: initial?.interest ?? '',
    escrow: initial?.escrow ?? '',
    fees: initial?.fees ?? '',
    unapplied: initial?.unapplied ?? '',
  })
  const firstField = useRevealFirstField()
  const set = (key: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [key]: e.target.value })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    onSave({
      date: form.date,
      total: cleanNumber(form.total),
      principal: cleanNumber(form.principal),
      interest: cleanNumber(form.interest),
      escrow: cleanNumber(form.escrow),
      fees: cleanNumber(form.fees),
      unapplied: cleanNumber(form.unapplied),
    })
  }
  return (
    <form onSubmit={submit} className="inset space-y-3">
      <p className="text-sm font-medium text-ink">{initial ? 'Correct a payment' : 'Add a payment'}</p>
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Field label="Payment date">
          <input ref={firstField} type="date" required value={form.date} onChange={set('date')} className="input w-full" />
        </Field>
        <Field label="Total">
          <input inputMode="decimal" value={form.total} onChange={set('total')} className="input w-full" />
        </Field>
        <Field label="Principal">
          <input inputMode="decimal" value={form.principal} onChange={set('principal')} className="input w-full" />
        </Field>
        <Field label="Interest">
          <input inputMode="decimal" value={form.interest} onChange={set('interest')} className="input w-full" />
        </Field>
        <Field label="Escrow">
          <input inputMode="decimal" value={form.escrow} onChange={set('escrow')} className="input w-full" />
        </Field>
        <Field label="Fees">
          <input inputMode="decimal" value={form.fees} onChange={set('fees')} className="input w-full" />
        </Field>
        <Field label="Unapplied">
          <input inputMode="decimal" value={form.unapplied} onChange={set('unapplied')} className="input w-full" />
        </Field>
      </div>
      <p className="text-xs text-sub">The payment is posted on the loan account as received, with its interest, escrow and fees split out; the rest reduces principal.</p>
      {error && <p role="alert" className="note note-error">{error}</p>}
      <div className="flex flex-wrap gap-2">
        <button type="submit" className="btn btn-primary" disabled={busy || !form.date}>{busy ? 'Saving…' : 'Save payment'}</button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>Cancel</button>
      </div>
    </form>
  )
}
