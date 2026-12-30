import { Fragment, type FormEvent, useCallback, useEffect, useMemo, useState } from 'react'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { createLoanPayment, createLoanTerm, deleteLoanPayment, deleteLoanTerm, getLoan, projectLoan, updateLoanPayment, updateLoanTerm } from '../../api/loans'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { Field } from '../Field'
import { Stat, Stats } from '../Stats'
import { errMsg } from '../../lib/errors'
import { addDecimal } from '../../lib/decimal'
import type { Account } from '../../types/account'
import type {
  LoanExtraSummary, LoanPaymentData, LoanPaymentInput, LoanProjection, LoanTermData, LoanTermInput, LoanView,
} from '../../types/loan'

function cleanNumber(value: string): string | null {
  const t = value.trim().replace(/[$,%\s]/g, '')
  if (t === '') return null
  return t
}

function TermForm({ initial, onSave, onCancel, busy, error }: {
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
          <input type="date" required value={form.effective_on} onChange={set('effective_on')} className="input w-full" />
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

function PaymentForm({ initial, onSave, onCancel, busy, error }: {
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
          <input type="date" required value={form.date} onChange={set('date')} className="input w-full" />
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

function LoanCurve({ past, projection }: { past: LoanView['balance_history']; projection: LoanProjection }) {
  const future = (projection.schedule ?? []).map((r) => ({ date: r.date, principal: r.balance }))
  const points = [...past, ...future]
  if (points.length < 2) return null
  const w = 640
  const h = 180
  const pad = 4
  const max = Math.max(...points.map((p) => Number(p.principal) || 0), 1)
  const allDates = points.map((p) => p.date).sort()
  const startTime = Date.parse(allDates[0])
  const endTime = Date.parse(allDates[allDates.length - 1])
  const span = Math.max(endTime - startTime, 1)
  const xy = (date: string, principal: string) => {
    const x = pad + ((Date.parse(date) - startTime) / span) * (w - pad * 2)
    const y = h - pad - ((Number(principal) || 0) / max) * (h - pad * 2)
    return `${x.toFixed(1)},${y.toFixed(1)}`
  }
  const pastLine = past.map((p) => xy(p.date, p.principal)).join(' ')
  const futureLine = past.length > 0
    ? [xy(past[past.length - 1].date, past[past.length - 1].principal), ...future.map((p) => xy(p.date, p.principal))].join(' ')
    : future.map((p) => xy(p.date, p.principal)).join(' ')
  const last = points[points.length - 1]
  return (
    <div className="mt-2">
      <svg viewBox={`0 0 ${w} ${h}`} className="h-44 w-full" role="img" aria-label="Loan balance over time, past and projected">
        <line x1={pad} y1={h - pad} x2={w - pad} y2={h - pad} stroke="var(--color-line)" strokeWidth="1" />
        {past.length > 1 && <polyline fill="none" stroke="var(--color-chart)" strokeWidth="2.5" points={pastLine} />}
        {future.length > 0 && <polyline fill="none" stroke="var(--color-chart)" strokeWidth="2" strokeDasharray="5 4" points={futureLine} />}
      </svg>
      <div className="flex flex-wrap justify-between gap-2 text-xs text-sub">
        <span>{past[0]?.date ?? recentDate()}</span>
        <span>Balance today <AmountDisplay amount={past.length ? past[past.length - 1].principal : last.principal} /></span>
        <span>{last.date} · estimate</span>
      </div>
    </div>
  )
}

function recentDate() {
  return new Date().toISOString().slice(0, 10)
}

function sumPayments(rows: LoanPaymentData[], key: 'total' | 'principal' | 'interest' | 'escrow' | 'fees' | 'unapplied') {
  return rows.reduce((sum, row) => addDecimal(sum, row[key] ?? '0'), '0')
}

function groupPayments(payments: LoanPaymentData[]) {
  const groups = new Map<string, LoanPaymentData[]>()
  for (const p of payments) {
    const year = p.date.slice(0, 4)
    groups.set(year, [...(groups.get(year) ?? []), p])
  }
  return [...groups.entries()]
}

function yearGroups(schedule: LoanProjection['schedule']) {
  const groups = new Map<string, NonNullable<LoanProjection['schedule']>>()
  for (const row of schedule ?? []) {
    const year = row.date.slice(0, 4)
    groups.set(year, [...(groups.get(year) ?? []), row])
  }
  return [...groups.entries()]
}

export function LoanPanel({ account, version }: { account: Account; version: number }) {
  const [view, setView] = useState<LoanView | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [reload, setReload] = useState(0)
  const [editing, setEditing] = useState<LoanTermData | 'new' | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  const [editingPayment, setEditingPayment] = useState<LoanPaymentData | 'new' | null>(null)
  const [paymentError, setPaymentError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [extraMonthly, setExtraMonthly] = useState('')
  const [extraOnceOn, setExtraOnceOn] = useState('')
  const [extraOnce, setExtraOnce] = useState('')
  const [extraBusy, setExtraBusy] = useState(false)
  const [extra, setExtra] = useState<LoanExtraSummary | null>(null)
  const [extraError, setExtraError] = useState<string | null>(null)

  const refresh = useCallback(() => setReload((n) => n + 1), [])

  useEffect(() => {
    let active = true
    getLoan(account.id)
      .then((v) => { if (active) { setView(v); setLoadError(null) } })
      .catch((err) => { if (active) setLoadError(errMsg(err)) })
    return () => { active = false }
  }, [account.id, reload, version])

  async function saveTerm(input: LoanTermInput) {
    setBusy(true)
    setFormError(null)
    try {
      if (editing && editing !== 'new') await updateLoanTerm(account.id, editing.id!, input)
      else await createLoanTerm(account.id, input)
      setEditing(null)
      refresh()
    } catch (err) {
      setFormError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  async function removeTerm(id: number) {
    if (!window.confirm('Delete this term? The terms will be worked out again from the remaining rows.')) return
    setBusy(true)
    try {
      await deleteLoanTerm(account.id, id)
      if (editing && editing !== 'new' && editing.id === id) setEditing(null)
      refresh()
    } catch (err) {
      setFormError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  async function savePayment(input: LoanPaymentInput) {
    setBusy(true)
    setPaymentError(null)
    try {
      if (editingPayment && editingPayment !== 'new' && editingPayment.id) {
        await updateLoanPayment(account.id, editingPayment.id, input)
      } else {
        await createLoanPayment(account.id, input)
      }
      setEditingPayment(null)
      setExtra(null)
      refresh()
    } catch (err) {
      setPaymentError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  async function removePayment(id: number) {
    if (!window.confirm('Delete this payment? The loan account entries it added are removed too.')) return
    setBusy(true)
    try {
      await deleteLoanPayment(account.id, id)
      if (editingPayment && editingPayment !== 'new' && editingPayment.id === id) setEditingPayment(null)
      setExtra(null)
      refresh()
    } catch (err) {
      setPaymentError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  async function calculateExtra(e: FormEvent) {
    e.preventDefault()
    setExtraBusy(true)
    setExtraError(null)
    try {
      const res = await projectLoan(account.id, {
        extra_monthly: cleanNumber(extraMonthly) ?? undefined,
        extra_once_on: extraOnceOn || undefined,
        extra_once: cleanNumber(extraOnce) ?? undefined,
      })
      setExtra(res)
    } catch (err) {
      setExtraError(errMsg(err))
    } finally {
      setExtraBusy(false)
    }
  }

  const groups = useMemo(() => yearGroups(view?.projection.schedule), [view])
  const paymentGroups = useMemo(() => groupPayments(view?.payments ?? []), [view?.payments])

  if (loadError && !view) {
    return (
      <section className="card card-pad mb-4" aria-label="Loan">
        <div role="alert" className="note note-error">Could not load loan details. <button type="button" className="underline" onClick={refresh}>Try again</button></div>
      </section>
    )
  }
  if (!view) {
    return <section className="card card-pad mb-4" aria-label="Loan"><p role="status" className="text-sub">Loading loan terms…</p></section>
  }
  const t = view.current_terms
  const proj = view.projection
  const missing = proj.missing ?? []
  const missingRate = missing.some((m) => m.includes('interest rate'))
  const missingPayment = missing.some((m) => m.includes('monthly payment'))
  const currency = view.currency || account.currency

  return (
    <section className="card card-pad mb-4 min-w-0 space-y-5" aria-label="Loan details">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="card-title">Loan</h2>
        <button type="button" className="btn btn-sm" onClick={() => { setFormError(null); setEditing('new') }}><Plus size={14} /> Add term</button>
      </div>

      <Stats label="Loan summary">
        <Stat label="Remaining principal"><AmountDisplay amount={view.principal} currency={currency} /></Stat>
        <Stat label="Interest rate">{t.rate ? `${t.rate}%${t.rate_type ? ` ${t.rate_type}` : ''}` : <span className="text-sub">Not set</span>}</Stat>
        <Stat label="Monthly payment">{t.principal_and_interest ? <AmountDisplay amount={t.principal_and_interest} currency={currency} /> : <span className="text-sub">Not set</span>}</Stat>
        <Stat label="Escrow">{t.escrow ? <AmountDisplay amount={t.escrow} currency={currency} /> : <span className="text-sub">—</span>}</Stat>
        <Stat label={proj.estimated ? 'Estimated payoff' : 'Payoff date'}>
          {proj.paid_off ? 'Paid off' : proj.payoff_date ? <span><DateDisplay value={proj.payoff_date} />{proj.estimated && <span className="ml-1 text-xs text-sub">Estimated</span>}</span> : <span className="text-sub">—</span>}
        </Stat>
        <Stat label="Remaining interest">{proj.payoff_date || proj.paid_off ? <AmountDisplay amount={proj.remaining_interest} currency={currency} /> : <span className="text-sub">—</span>}</Stat>
      </Stats>

      {proj.note && <p role="status" className="note note-warn">{proj.note}</p>}
      {missing.length > 0 && (
        <div className="note note-warn space-y-2">
          <p>Payoff date cannot be worked out yet: missing {missing.join(', ')}. Fill it in below and the schedule appears immediately.</p>
          {(missingRate || missingPayment) && !editing && (
            <button type="button" className="btn btn-sm" onClick={() => { setFormError(null); setEditing('new') }}>Fill in terms</button>
          )}
        </div>
      )}
      {t.rate_changes_on && <p className="text-xs text-sub">Rate may next change on <DateDisplay value={t.rate_changes_on} />.</p>}
      {t.interest_only_until && <p className="text-xs text-sub">Interest-only through <DateDisplay value={t.interest_only_until} />.</p>}
      {t.credit_limit && <p className="text-xs text-sub">Credit limit <AmountDisplay amount={t.credit_limit} currency={currency} />.</p>}

      <LoanCurve past={view.balance_history} projection={proj} />

      {editing && (
        <TermForm
          key={editing === 'new' ? 'new' : editing.id}
          initial={editing === 'new' ? undefined : editing}
          busy={busy}
          error={formError}
          onSave={(input) => void saveTerm(input)}
          onCancel={() => { setEditing(null); setFormError(null) }}
        />
      )}

      <div>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="font-semibold text-ink">Payment history</h3>
          <button type="button" className="btn btn-sm" onClick={() => { setPaymentError(null); setEditingPayment('new') }}><Plus size={14} /> Add payment</button>
        </div>
        {editingPayment && (
          <div className="mt-2">
            <PaymentForm
              key={editingPayment === 'new' ? 'new' : editingPayment.id}
              initial={editingPayment === 'new' ? undefined : editingPayment}
              busy={busy}
              error={paymentError}
              onSave={(input) => void savePayment(input)}
              onCancel={() => { setEditingPayment(null); setPaymentError(null) }}
            />
          </div>
        )}
        {view.payments.length > 0 && (
          <div className="mt-2 overflow-x-auto">
            <table className="w-full min-w-[42rem] text-left text-sm">
              <thead className="table-head">
                <tr>
                  <th className="px-2 py-1 font-medium">Date</th>
                  <th className="px-2 py-1 text-right font-medium">Total</th>
                  <th className="px-2 py-1 text-right font-medium">Principal</th>
                  <th className="px-2 py-1 text-right font-medium">Interest</th>
                  <th className="px-2 py-1 text-right font-medium">Escrow</th>
                  <th className="px-2 py-1 text-right font-medium">Fees</th>
                  <th className="px-2 py-1 text-right font-medium">Unapplied</th>
                  <th className="px-2 py-1 font-medium"> </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {paymentGroups.map(([year, rows]) => (
                  <Fragment key={year}>
                    {rows.map((p, i) => (
                      <tr key={p.id ?? `${p.date}-${i}`}>
                        <td className="whitespace-nowrap px-2 py-1"><DateDisplay value={p.date} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={p.total} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={p.principal} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={p.interest} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={p.escrow} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={p.fees} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={p.unapplied} currency={currency} /></td>
                        <td className="whitespace-nowrap px-2 py-1 text-right">
                          <button type="button" className="icon-btn" aria-label="Edit payment" onClick={() => { setPaymentError(null); setEditingPayment(p) }}><Pencil size={14} /></button>
                          <button type="button" className="icon-btn" aria-label="Delete payment" onClick={() => p.id && void removePayment(p.id)}><Trash2 size={14} /></button>
                        </td>
                      </tr>
                    ))}
                    <tr className="bg-surface text-xs font-medium">
                      <td className="whitespace-nowrap px-2 py-1">{year} total</td>
                      <td className="px-2 py-1 text-right"><AmountDisplay amount={sumPayments(rows, 'total')} currency={currency} /></td>
                      <td className="px-2 py-1 text-right"><AmountDisplay amount={sumPayments(rows, 'principal')} currency={currency} /></td>
                      <td className="px-2 py-1 text-right"><AmountDisplay amount={sumPayments(rows, 'interest')} currency={currency} /></td>
                      <td className="px-2 py-1 text-right"><AmountDisplay amount={sumPayments(rows, 'escrow')} currency={currency} /></td>
                      <td className="px-2 py-1 text-right"><AmountDisplay amount={sumPayments(rows, 'fees')} currency={currency} /></td>
                      <td className="px-2 py-1 text-right"><AmountDisplay amount={sumPayments(rows, 'unapplied')} currency={currency} /></td>
                      <td />
                    </tr>
                  </Fragment>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {view.term_rows.length > 0 && (
        <details className="rounded-lg border border-line p-3">
          <summary className="cursor-pointer font-semibold text-ink">Terms and history ({view.term_rows.length} rows)</summary>
          <div className="mt-3 space-y-4">
            {view.terms_history.length > 0 && (
              <ol className="space-y-1 text-sm">
                {view.terms_history.map((day) => (
                  <li key={day.effective_on} className="wrap-anywhere">
                    <DateDisplay value={day.effective_on} />: {Object.entries(day.terms).filter(([, v]) => v !== undefined && v !== '').map(([k, v]) => `${k.replace(/_/g, ' ')} ${v}`).join(' · ')}
                  </li>
                ))}
              </ol>
            )}
            <div className="overflow-x-auto">
              <table className="w-full min-w-[36rem] text-left text-sm">
                <thead className="table-head">
                  <tr>
                    <th className="px-2 py-1 font-medium">Effective</th>
                    <th className="px-2 py-1 font-medium">Source</th>
                    <th className="px-2 py-1 font-medium">Terms</th>
                    <th className="px-2 py-1 font-medium"> </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {view.term_rows.map((row) => (
                    <tr key={row.id}>
                      <td className="whitespace-nowrap px-2 py-1"><DateDisplay value={row.effective_on} /></td>
                      <td className="px-2 py-1 capitalize">{row.source}</td>
                      <td className="wrap-anywhere px-2 py-1 text-xs text-body">
                        {Object.entries(row).filter(([k, v]) => !['id', 'effective_on', 'source', 'import_job_id', 'created_at', 'updated_at'].includes(k) && v !== undefined && v !== '').map(([k, v]) => `${k.replace(/_/g, ' ')} ${v}`).join(' · ') || '—'}
                      </td>
                      <td className="whitespace-nowrap px-2 py-1 text-right">
                        <button type="button" className="icon-btn" aria-label="Edit term" onClick={() => { setFormError(null); setEditing(row) }}><Pencil size={14} /></button>
                        <button type="button" className="icon-btn" aria-label="Delete term" onClick={() => void removeTerm(row.id!)}><Trash2 size={14} /></button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </details>
      )}

      {groups.length > 0 && (
        <div>
          <h3 className="font-semibold text-ink">Amortization schedule</h3>
          <p className="text-xs text-sub">Grouped by year. Open a year to see each month.</p>
          <div className="mt-2 space-y-1.5">
            {groups.map(([year, rows]) => {
              const interest = rows.reduce((sum, r) => addDecimal(sum, r.interest), '0')
              const principal = rows.reduce((sum, r) => addDecimal(addDecimal(sum, r.principal), r.extra ?? '0'), '0')
              return (
                <details key={year} className="rounded-lg border border-line px-3 py-2">
                  <summary className="flex cursor-pointer flex-wrap items-center justify-between gap-2 text-sm">
                    <span className="font-medium">{year}</span>
                    <span className="text-xs text-sub">Interest <AmountDisplay amount={interest} currency={currency} /> · Principal <AmountDisplay amount={principal} currency={currency} /></span>
                  </summary>
                  <div className="mt-2 overflow-x-auto">
                    <table className="w-full min-w-[32rem] text-left text-xs">
                      <thead className="table-head">
                        <tr>
                          <th className="px-2 py-1 font-medium">Date</th>
                          <th className="px-2 py-1 text-right font-medium">Payment</th>
                          <th className="px-2 py-1 text-right font-medium">Interest</th>
                          <th className="px-2 py-1 text-right font-medium">Principal</th>
                          <th className="px-2 py-1 text-right font-medium">Extra</th>
                          <th className="px-2 py-1 text-right font-medium">Balance</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-line">
                        {rows.map((r) => (
                          <tr key={r.date}>
                            <td className="whitespace-nowrap px-2 py-1"><DateDisplay value={r.date} hideYearWhenCurrent={false} /></td>
                            <td className="px-2 py-1 text-right"><AmountDisplay amount={r.payment} currency={currency} /></td>
                            <td className="px-2 py-1 text-right"><AmountDisplay amount={r.interest} currency={currency} /></td>
                            <td className="px-2 py-1 text-right"><AmountDisplay amount={r.principal} currency={currency} /></td>
                            <td className="px-2 py-1 text-right"><AmountDisplay amount={r.extra} currency={currency} /></td>
                            <td className="px-2 py-1 text-right"><AmountDisplay amount={r.balance} currency={currency} /></td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </details>
              )
            })}
          </div>
        </div>
      )}

      <form onSubmit={(e) => void calculateExtra(e)} className="rounded-lg border border-line p-3">
        <h3 className="font-semibold text-ink">Extra payment what-if</h3>
        <p className="text-xs text-sub">Nothing here is saved or changes your ledger.</p>
        <div className="mt-3 grid items-end gap-3 sm:grid-cols-3">
          <Field label="Extra each month">
            <input inputMode="decimal" value={extraMonthly} onChange={(e) => setExtraMonthly(e.target.value)} className="input w-full" placeholder="0" />
          </Field>
          <Field label="One-time extra on">
            <input type="date" value={extraOnceOn} onChange={(e) => setExtraOnceOn(e.target.value)} className="input w-full" />
          </Field>
          <Field label="One-time amount">
            <input inputMode="decimal" value={extraOnce} onChange={(e) => setExtraOnce(e.target.value)} className="input w-full" placeholder="0" />
          </Field>
        </div>
        {extraError && <p role="alert" className="note note-error mt-2">{extraError}</p>}
        <button type="submit" className="btn btn-tint mt-3" disabled={extraBusy}>{extraBusy ? 'Calculating…' : 'Calculate'}</button>
        {extra && (
          <div className="mt-3">
            <Stats label="Extra payment result">
              <Stat label="Payoff date">{extra.projection.payoff_date ? <DateDisplay value={extra.projection.payoff_date} /> : '—'}</Stat>
              <Stat label="Months earlier">{extra.months_earlier}</Stat>
              <Stat label="Interest saved"><AmountDisplay amount={extra.interest_saved} currency={currency} /></Stat>
            </Stats>
            {extra.projection.note && <p className="mt-1 text-xs text-warn">{extra.projection.note}</p>}
          </div>
        )}
      </form>
    </section>
  )
}

