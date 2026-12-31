import { Pencil, Plus, Trash2 } from 'lucide-react'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { TermForm } from './LoanForms'
import { changedLines, formatRate, termField, termLines } from './loanFormat'
import type { LoanTermData, LoanTermInput, LoanView } from '../../types/loan'

function TermValue({ field, value, currency }: { field: string; value: string | undefined; currency: string }) {
  if (value === undefined || value === '') return <span className="text-sub">not set</span>
  const meta = termField(field)
  if (meta?.kind === 'rate') return <>{formatRate(value)}</>
  if (meta?.kind === 'money') return <AmountDisplay amount={value} currency={currency} />
  if (meta?.kind === 'date') return <DateDisplay value={value} hideYearWhenCurrent={false} />
  if (field === 'rate_type') return <>{value.charAt(0).toUpperCase() + value.slice(1)}</>
  return <>{value}</>
}

export function LoanTermsSection({ view, currency, editing, busy, error, onAdd, onEdit, onCancel, onSave, onDelete }: {
  view: LoanView
  currency: string
  editing: LoanTermData | 'new' | null
  busy: boolean
  error: string | null
  onAdd: () => void
  onEdit: (row: LoanTermData) => void
  onCancel: () => void
  onSave: (input: LoanTermInput) => void
  onDelete: (id: number) => void
}) {
  const current = termLines(view.current_terms)
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold text-ink">Current terms</h3>
        <button type="button" className="btn btn-sm" onClick={onAdd}><Plus size={14} /> Add term</button>
      </div>
      {editing && (
        <TermForm
          key={editing === 'new' ? 'new' : editing.id}
          initial={editing === 'new' ? undefined : editing}
          busy={busy}
          error={error}
          onSave={onSave}
          onCancel={onCancel}
        />
      )}
      {current.length > 0 ? (
        <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2 lg:grid-cols-3">
          {current.map((line) => (
            <div key={line.key} className="min-w-0">
              <dt className="text-xs text-sub">{line.label}</dt>
              <dd className="text-sm font-medium text-ink"><TermValue field={line.key} value={line.value} currency={currency} /></dd>
            </div>
          ))}
        </dl>
      ) : (
        <p className="text-sm text-sub">No terms recorded yet. Use Add term to set the rate and payment.</p>
      )}

      {view.terms_history.length > 0 && (
        <div>
          <h4 className="text-sm font-semibold text-ink">What changed</h4>
          <ul className="mt-1 space-y-1 text-sm">
            {view.terms_history.map((day) => (
              <li key={day.effective_on} className="wrap-anywhere">
                <DateDisplay value={day.effective_on} hideYearWhenCurrent={false} />:{' '}
                {changedLines(day).map((line, i) => (
                  <span key={line.key}>
                    {i > 0 && ' · '}
                    {line.label}: <TermValue field={line.key} value={line.value} currency={currency} />
                  </span>
                ))}
              </li>
            ))}
          </ul>
        </div>
      )}

      {view.term_rows.length > 0 && (
        <div>
          <h4 className="text-sm font-semibold text-ink">Term records</h4>
          <div className="mt-1 overflow-x-auto">
            <table className="w-full min-w-[36rem] text-left text-sm">
              <thead className="table-head">
                <tr>
                  <th className="px-2 py-1 font-medium">Effective</th>
                  <th className="px-2 py-1 font-medium">Source</th>
                  <th className="px-2 py-1 font-medium">Terms</th>
                  <th className="px-2 py-1 font-medium"><span className="sr-only">Actions</span></th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {view.term_rows.map((row) => {
                  const lines = termLines(row)
                  return (
                    <tr key={row.id}>
                      <td className="whitespace-nowrap px-2 py-1"><DateDisplay value={row.effective_on} hideYearWhenCurrent={false} /></td>
                      <td className="px-2 py-1">{row.source ? row.source.charAt(0).toUpperCase() + row.source.slice(1) : '—'}</td>
                      <td className="wrap-anywhere px-2 py-1 text-xs text-body">
                        {lines.length > 0 ? lines.map((line, i) => (
                          <span key={line.key}>
                            {i > 0 && ' · '}
                            {line.label}: <TermValue field={line.key} value={line.value} currency={currency} />
                          </span>
                        )) : 'No values'}
                      </td>
                      <td className="whitespace-nowrap px-2 py-1 text-right">
                        <button type="button" className="icon-btn" aria-label="Edit term" onClick={() => onEdit(row)}><Pencil size={14} /></button>
                        <button type="button" className="icon-btn" aria-label="Delete term" disabled={!row.id || busy} onClick={() => row.id && onDelete(row.id)}><Trash2 size={14} /></button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
      {error && !editing && <p role="alert" className="note note-error">{error}</p>}
    </div>
  )
}
