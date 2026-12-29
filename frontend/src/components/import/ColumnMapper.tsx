import type { ColumnMapping, SampleRow } from '../../types/transaction'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'
import { DATE_FORMATS } from './dateFormats'
import { SampleTable } from './SampleTable'

// The column pickers for manual CSV mapping, per amount shape (#542): one
// signed Amount column, or separate money-out (debit) and money-in (credit).
export type AmountShape = 'single' | 'split'
type MappingKey = 'date' | 'amount' | 'debit' | 'credit' | 'description' | 'balance' | 'activity' | 'symbol' | 'quantity'
const FIELDS: Record<AmountShape, Array<{ key: MappingKey; label: string }>> = {
  single: [
    { key: 'date', label: 'Date' },
    { key: 'amount', label: 'Amount' },
    { key: 'description', label: 'Description' },
  ],
  split: [
    { key: 'date', label: 'Date' },
    { key: 'debit', label: 'Money out (debit)' },
    { key: 'credit', label: 'Money in (credit)' },
    { key: 'description', label: 'Description' },
  ],
}

export function ColumnMapper({ headers, samples = [], shape, mapping, accountCurrency, disabled = false, onShape, onMapping }: {
  headers: string[]
  samples?: SampleRow[]
  shape: AmountShape
  mapping: Partial<ColumnMapping>
  accountCurrency?: string
  disabled?: boolean
  onShape: (shape: AmountShape) => void
  onMapping: (mapping: Partial<ColumnMapping>) => void
}) {
  const codes = [...new Set([accountCurrency?.toUpperCase(), mapping.currency_code].filter((code) => !!code))]
  return (
    <div className="note note-warn">
      <p className="mb-2 text-sm font-medium text-warn">Map your columns</p>
      {headers.every((name, index) => name === `Column ${index + 1}`) && (
        <p className="mb-2 text-sm text-body">Match the numbered columns from left to right in your file, then preview the first transaction.</p>
      )}
      <SampleTable headers={headers} samples={samples} />
      <fieldset className="mb-2">
        <legend className="mb-1 text-xs font-medium text-sub">How does the file show amounts?</legend>
        <div className="flex flex-col gap-1 text-sm text-ink sm:flex-row sm:gap-4">
          <label className="flex items-center gap-1.5">
            <input type="radio" name="amount-shape" disabled={disabled} checked={shape === 'single'} onChange={() => onShape('single')} />
            One amount column
          </label>
          <label className="flex items-center gap-1.5">
            <input type="radio" name="amount-shape" disabled={disabled} checked={shape === 'split'} onChange={() => onShape('split')} />
            Separate debit &amp; credit columns
          </label>
        </div>
      </fieldset>
      <div className={`grid grid-cols-1 gap-2 sm:grid-cols-2`}>
        {FIELDS[shape].map((f) => (
          <Field key={f.key} label={f.label}>
            <select
              className={inputClass}
              disabled={disabled}
              value={mapping[f.key] ?? ''}
              onChange={(e) => onMapping({ ...mapping, ...(f.key === 'amount' && { unsigned: undefined }), [f.key]: e.target.value })}
            >
              <option value="">(column)</option>
              {headers.map((h, i) => <option key={`${i}-${h}`} value={h}>{h}</option>)}
            </select>
          </Field>
        ))}
        <Field label="How dates are written (optional)">
          <select
            className={inputClass}
            disabled={disabled}
            value={mapping.date_format ?? ''}
            onChange={(e) => onMapping({ ...mapping, date_format: e.target.value || undefined })}
          >
            <option value="">(automatic)</option>
            {DATE_FORMATS.map((f) => <option key={f} value={f}>{f}</option>)}
          </select>
        </Field>
        {(['activity', 'symbol', 'quantity'] as const).map((key) => (
          <Field key={key} label={`${key === 'activity' ? 'Activity' : key === 'symbol' ? 'Symbol' : 'Quantity'} (optional)`}>
            <select
              className={inputClass}
              disabled={disabled}
              value={mapping[key] ?? ''}
              onChange={(e) => onMapping({ ...mapping, [key]: e.target.value || undefined })}
            >
              <option value="">(not set)</option>
              {headers.map((h, i) => <option key={`${i}-${h}`} value={h}>{h}</option>)}
            </select>
          </Field>
        ))}
        <Field label="Currency of the amounts (optional)">
          <select
            className={inputClass}
            disabled={disabled}
            value={mapping.currency_code ? `all:${mapping.currency_code}` : mapping.currency ? `column:${mapping.currency}` : ''}
            onChange={(e) => {
              const [kind, name] = [e.target.value.slice(0, e.target.value.indexOf(':')), e.target.value.slice(e.target.value.indexOf(':') + 1)]
              onMapping({ ...mapping, currency: kind === 'column' ? name : undefined, currency_code: kind === 'all' ? name : undefined })
            }}
          >
            <option value="">(find it for me)</option>
            {codes.map((code) => <option key={code} value={`all:${code}`}>All in {code}</option>)}
            {headers.map((h, i) => <option key={`${i}-${h}`} value={`column:${h}`}>{h}</option>)}
          </select>
        </Field>
        <Field label="Balance after each line (optional)">
          <select className={inputClass} disabled={disabled} value={mapping.balance ?? ''} onChange={(e) => onMapping({ ...mapping, balance: e.target.value })}>
            <option value="">(find it for me)</option>
            {headers.map((h, i) => <option key={`${i}-${h}`} value={h}>{h}</option>)}
          </select>
        </Field>
      </div>
    </div>
  )
}
