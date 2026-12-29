import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import type { LoanPaymentData, LoanTermParts, LoanPreview as LoanPreviewData } from '../../types/loan'

const TERM_FIELDS: Array<{ key: keyof LoanTermParts; label: string; kind: 'rate' | 'money' | 'date' | 'text' }> = [
  { key: 'rate', label: 'Interest rate', kind: 'rate' },
  { key: 'rate_type', label: 'Rate type', kind: 'text' },
  { key: 'rate_changes_on', label: 'Next rate change', kind: 'date' },
  { key: 'principal_and_interest', label: 'Monthly principal & interest', kind: 'money' },
  { key: 'escrow', label: 'Escrow', kind: 'money' },
  { key: 'matures_on', label: 'Matures', kind: 'date' },
  { key: 'interest_only_until', label: 'Interest-only until', kind: 'date' },
  { key: 'opened_on', label: 'Loan date', kind: 'date' },
  { key: 'original_amount', label: 'Original amount', kind: 'money' },
  { key: 'credit_limit', label: 'Credit limit', kind: 'money' },
  { key: 'escrow_balance', label: 'Escrow balance', kind: 'money' },
]

function TermValue({ field, value, currency }: { field: typeof TERM_FIELDS[number]; value?: string; currency?: string }) {
  if (value === undefined || value === null || value === '') return null
  if (field.kind === 'rate') return <span>{value}%</span>
  if (field.kind === 'money') return <AmountDisplay amount={value} currency={currency} />
  if (field.kind === 'date') return <DateDisplay value={value} />
  return <span className="capitalize">{value}</span>
}

export function LoanPreview({ loan, currency }: { loan: LoanPreviewData; currency?: string }) {
  const shown = TERM_FIELDS.filter((f) => loan.terms[f.key] !== undefined && loan.terms[f.key] !== '')
  const changed = new Set(loan.changed ?? [])
  const prior = loan.previous ?? {}
  return (
    <section className="inset space-y-3 text-sm" aria-label="Loan terms and payments">
      <div>
        <h3 className="font-semibold text-ink">Loan terms read{loan.effective_on && <> · effective <DateDisplay value={loan.effective_on} /></>}</h3>
        {shown.length === 0 ? (
          <p className="text-sub">No loan terms were printed.</p>
        ) : (
          <dl className="mt-2 grid grid-cols-2 gap-x-4 gap-y-1.5 md:grid-cols-3">
            {shown.map((f) => (
              <div key={f.key} className="min-w-0">
                <dt className="text-xs text-sub">{f.label}</dt>
                <dd className="wrap-anywhere"><TermValue field={f} value={loan.terms[f.key]} currency={currency} /></dd>
              </div>
            ))}
          </dl>
        )}
        {changed.size > 0 && loan.previous && (
          <div className="mt-2 rounded-lg border border-line px-2.5 py-2">
            <p className="text-xs font-medium text-sub">Changed from the previous terms</p>
            <ul className="mt-1 space-y-1">
              {TERM_FIELDS.filter((f) => changed.has(f.key)).map((f) => (
                <li key={f.key} className="wrap-anywhere">
                  {f.label}: <TermValue field={f} value={prior[f.key]} currency={currency} /> →{' '}
                  <span className="font-medium"><TermValue field={f} value={loan.terms[f.key]} currency={currency} /></span>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
      {loan.payments.length > 0 && (
        <div>
          <h3 className="font-semibold text-ink">Payments</h3>
          <div className="mt-1.5 overflow-x-auto">
            <table className="w-full min-w-[34rem] text-left text-sm">
              <thead className="table-head">
                <tr>
                  <th className="px-2 py-1 font-medium">Date</th>
                  <th className="px-2 py-1 text-right font-medium">Total</th>
                  <th className="px-2 py-1 text-right font-medium">Principal</th>
                  <th className="px-2 py-1 text-right font-medium">Interest</th>
                  <th className="px-2 py-1 text-right font-medium">Escrow</th>
                  <th className="px-2 py-1 text-right font-medium">Fees</th>
                  <th className="px-2 py-1 text-right font-medium">Unapplied</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {loan.payments.map((p: LoanPaymentData, i: number) => (
                  <tr key={`${p.date}-${i}`}>
                    <td className="whitespace-nowrap px-2 py-1"><DateDisplay value={p.date} /></td>
                    <td className="px-2 py-1 text-right"><AmountDisplay amount={p.total} currency={currency} /></td>
                    <td className="px-2 py-1 text-right"><AmountDisplay amount={p.principal} currency={currency} /></td>
                    <td className="px-2 py-1 text-right"><AmountDisplay amount={p.interest} currency={currency} /></td>
                    <td className="px-2 py-1 text-right"><AmountDisplay amount={p.escrow} currency={currency} /></td>
                    <td className="px-2 py-1 text-right"><AmountDisplay amount={p.fees} currency={currency} /></td>
                    <td className="px-2 py-1 text-right"><AmountDisplay amount={p.unapplied} currency={currency} /></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
      {(loan.notes?.length ?? 0) > 0 && (
        <ul className="space-y-1 text-xs text-warn">
          {loan.notes!.map((n) => <li key={n}>{n}</li>)}
        </ul>
      )}
    </section>
  )
}

