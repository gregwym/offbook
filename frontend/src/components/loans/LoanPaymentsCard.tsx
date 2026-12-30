import { Fragment, useMemo, useState } from 'react'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { createLoanPayment, deleteLoanPayment, updateLoanPayment } from '../../api/loans'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { errMsg } from '../../lib/errors'
import { isZero } from '../../lib/decimal'
import { PaymentForm } from './LoanForms'
import { groupPayments, paymentYear, sumPayments } from './loanFormat'
import type { LoanPaymentData, LoanPaymentInput, LoanView } from '../../types/loan'

export function LoanPaymentsCard({ accountId, view, currency, onChanged }: {
  accountId: number
  view: LoanView
  currency: string
  onChanged: () => void
}) {
  const [editing, setEditing] = useState<LoanPaymentData | 'new' | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [showAll, setShowAll] = useState(false)
  const [openId, setOpenId] = useState<string | null>(null)

  const groups = useMemo(() => groupPayments(view.payments), [view.payments])
  const latest = useMemo(() => [...view.payments].sort((a, b) => b.date.localeCompare(a.date) || (b.id ?? 0) - (a.id ?? 0)).slice(0, 3), [view.payments])
  const focus = paymentYear(view)
  const hasFees = view.payments.some((p) => p.fees && !isZero(p.fees))
  const hasUnapplied = view.payments.some((p) => p.unapplied && !isZero(p.unapplied))
  const columns = 3 + 2 + (hasFees ? 1 : 0) + (hasUnapplied ? 1 : 0)

  const refresh = () => {
    setError(null)
    onChanged()
  }

  async function save(input: LoanPaymentInput) {
    setBusy(true)
    setError(null)
    try {
      if (editing && editing !== 'new' && editing.id) await updateLoanPayment(accountId, editing.id, input)
      else await createLoanPayment(accountId, input)
      setEditing(null)
      setOpenId(null)
      refresh()
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  async function remove(id: number) {
    if (!window.confirm('Delete this payment? The loan account entries it added are removed too.')) return
    setBusy(true)
    setError(null)
    try {
      await deleteLoanPayment(accountId, id)
      if (editing && editing !== 'new' && editing.id === id) setEditing(null)
      setOpenId(null)
      refresh()
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  const rowKey = (p: LoanPaymentData, index: number) => String(p.id ?? `${p.date}-${index}`)
  const paymentButtonLabel = (p: LoanPaymentData) => `Payment on ${p.date}`

  const row = (p: LoanPaymentData, index: number) => {
    const key = rowKey(p, index)
    const isOpen = openId === key
    const panelID = `payment-detail-${key}`
    return (
      <Fragment key={key}>
        <tr>
          <td className="whitespace-nowrap px-2 py-1">
            <button type="button" className="font-medium text-ink hover:underline" aria-expanded={isOpen} aria-controls={panelID} aria-label={paymentButtonLabel(p)} onClick={() => setOpenId(isOpen ? null : key)}>
              <DateDisplay value={p.date} />
            </button>
          </td>
          <td className="px-2 py-1 text-right"><AmountDisplay amount={p.total} currency={currency} /></td>
          <td className="px-2 py-1 text-right"><AmountDisplay amount={p.principal} currency={currency} /></td>
          <td className="hidden px-2 py-1 text-right sm:table-cell"><AmountDisplay amount={p.interest} currency={currency} /></td>
          <td className="hidden px-2 py-1 text-right sm:table-cell"><AmountDisplay amount={p.escrow} currency={currency} /></td>
          {hasFees && <td className="hidden px-2 py-1 text-right sm:table-cell"><AmountDisplay amount={p.fees} currency={currency} /></td>}
          {hasUnapplied && <td className="hidden px-2 py-1 text-right sm:table-cell"><AmountDisplay amount={p.unapplied} currency={currency} /></td>}
        </tr>
        {isOpen && (
          <tr id={panelID} className="bg-muted/40">
            <td colSpan={columns} className="px-2 py-3">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <dl className="flex flex-wrap gap-x-5 gap-y-1 text-xs">
                  <div className="flex gap-1"><dt className="text-sub">Principal</dt><dd><AmountDisplay amount={p.principal} currency={currency} /></dd></div>
                  <div className="flex gap-1"><dt className="text-sub">Interest</dt><dd><AmountDisplay amount={p.interest} currency={currency} /></dd></div>
                  <div className="flex gap-1"><dt className="text-sub">Escrow</dt><dd><AmountDisplay amount={p.escrow} currency={currency} /></dd></div>
                  {p.fees && !isZero(p.fees) && <div className="flex gap-1"><dt className="text-sub">Fees</dt><dd><AmountDisplay amount={p.fees} currency={currency} /></dd></div>}
                  {p.unapplied && !isZero(p.unapplied) && <div className="flex gap-1"><dt className="text-sub">Unapplied</dt><dd><AmountDisplay amount={p.unapplied} currency={currency} /></dd></div>}
                </dl>
                <div className="flex flex-wrap gap-2">
                  <button type="button" className="btn btn-sm" aria-label="Edit payment" onClick={() => { setError(null); setEditing(p) }}><Pencil size={14} /> Edit</button>
                  <button type="button" className="btn btn-sm btn-quiet-danger" aria-label="Delete payment" disabled={!p.id || busy} onClick={() => p.id && void remove(p.id)}><Trash2 size={14} /> Delete</button>
                </div>
              </div>
            </td>
          </tr>
        )}
      </Fragment>
    )
  }

  const summaryRow = (label: string, rows: LoanPaymentData[], key: string) => (
    <tr key={key} className="bg-surface text-xs font-medium sm:text-sm">
      <td className="whitespace-nowrap px-2 py-2 font-semibold text-ink">{label}</td>
      <td className="px-2 py-2 text-right"><AmountDisplay amount={sumPayments(rows, 'total')} currency={currency} /></td>
      <td className="px-2 py-2 text-right"><AmountDisplay amount={sumPayments(rows, 'principal')} currency={currency} /></td>
      <td className="hidden px-2 py-2 text-right sm:table-cell"><AmountDisplay amount={sumPayments(rows, 'interest')} currency={currency} /></td>
      <td className="hidden px-2 py-2 text-right sm:table-cell"><AmountDisplay amount={sumPayments(rows, 'escrow')} currency={currency} /></td>
      {hasFees && <td className="hidden px-2 py-2 text-right sm:table-cell"><AmountDisplay amount={sumPayments(rows, 'fees')} currency={currency} /></td>}
      {hasUnapplied && <td className="hidden px-2 py-2 text-right sm:table-cell"><AmountDisplay amount={sumPayments(rows, 'unapplied')} currency={currency} /></td>}
    </tr>
  )

  const focusRows = focus ? view.payments.filter((p) => p.date.slice(0, 4) === focus.year) : []
  const total = view.payments.length

  return (
    <section className="card card-pad" aria-labelledby="loan-payments-title">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="loan-payments-title" className="card-title">Payments</h2>
        <button type="button" className="btn btn-sm" onClick={() => { setError(null); setEditing('new') }}><Plus size={14} /> Add payment</button>
      </div>
      {editing && (
        <div className="mt-3">
          <PaymentForm
            key={editing === 'new' ? 'new' : editing.id ?? editing.date}
            initial={editing === 'new' ? undefined : editing}
            busy={busy}
            error={error}
            onSave={(input) => void save(input)}
            onCancel={() => { setEditing(null); setError(null) }}
          />
        </div>
      )}
      {view.payments.length === 0 ? (
        <p className="mt-3 text-sm text-sub">No payments recorded yet. Use Add payment to record one.</p>
      ) : (
        <>
          <div className="mt-2 overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead className="table-head">
                <tr>
                  <th className="px-2 py-1 font-medium">Date</th>
                  <th className="px-2 py-1 text-right font-medium">Total</th>
                  <th className="px-2 py-1 text-right font-medium">Principal</th>
                  <th className="hidden px-2 py-1 text-right font-medium sm:table-cell">Interest</th>
                  <th className="hidden px-2 py-1 text-right font-medium sm:table-cell">Escrow</th>
                  {hasFees && <th className="hidden px-2 py-1 text-right font-medium sm:table-cell">Fees</th>}
                  {hasUnapplied && <th className="hidden px-2 py-1 text-right font-medium sm:table-cell">Unapplied</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {!showAll && focus && summaryRow(`${focus.year} ${focus.current ? 'so far' : 'total'}`, focusRows, `summary-${focus.year}`)}
                {showAll
                  ? groups.map(([year, rows]) => (
                    <Fragment key={year}>
                      {summaryRow(`${year} ${year === view.as_of.slice(0, 4) ? 'so far' : 'total'}`, rows, `year-${year}`)}
                      {rows.map(row)}
                    </Fragment>
                  ))
                  : latest.map(row)}
              </tbody>
            </table>
          </div>
          {total > 3 && (
            <button type="button" className="link mt-2 min-h-10 text-sm" aria-expanded={showAll} onClick={() => { setShowAll((v) => !v); setOpenId(null) }}>
              {showAll ? `Show fewer of ${total} payments` : `Show all ${total} payments`}
            </button>
          )}
        </>
      )}
      {error && !editing && <p role="alert" className="note note-error mt-3">{error}</p>}
    </section>
  )
}
