import type { ColumnMapping } from '../../types/transaction'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'

// The column pickers for manual CSV mapping, per amount shape (#542): one
// signed Amount column, or separate money-out (debit) and money-in (credit).
export type AmountShape = 'single' | 'split'
type MappingKey = 'date' | 'amount' | 'debit' | 'credit' | 'description'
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

export function ColumnMapper({ headers, shape, mapping, onShape, onMapping }: {
  headers: string[]
  shape: AmountShape
  mapping: Partial<ColumnMapping>
  onShape: (shape: AmountShape) => void
  onMapping: (mapping: Partial<ColumnMapping>) => void
}) {
  return (
    <div className="note note-warn">
      <p className="mb-2 text-sm font-medium text-warn">Map your columns</p>
      {headers.every((name, index) => name === `Column ${index + 1}`) && (
        <p className="mb-2 text-sm text-body">Match the numbered columns from left to right in your file, then preview the first transaction.</p>
      )}
      <fieldset className="mb-2">
        <legend className="mb-1 text-xs font-medium text-sub">How does the file show amounts?</legend>
        <div className="flex flex-col gap-1 text-sm text-ink sm:flex-row sm:gap-4">
          <label className="flex items-center gap-1.5">
            <input type="radio" name="amount-shape" checked={shape === 'single'} onChange={() => onShape('single')} />
            One amount column
          </label>
          <label className="flex items-center gap-1.5">
            <input type="radio" name="amount-shape" checked={shape === 'split'} onChange={() => onShape('split')} />
            Separate debit &amp; credit columns
          </label>
        </div>
      </fieldset>
      <div className={`grid grid-cols-1 gap-2 sm:grid-cols-2`}>
        {FIELDS[shape].map((f) => (
          <Field key={f.key} label={f.label}>
            <select
              className={inputClass}
              value={mapping[f.key] ?? ''}
              onChange={(e) => onMapping({ ...mapping, [f.key]: e.target.value })}
            >
              <option value="">(column)</option>
              {headers.map((h) => <option key={h} value={h}>{h}</option>)}
            </select>
          </Field>
        ))}
        <Field label="Balance after each line (optional)">
          <select className={inputClass} value={mapping.balance ?? ''} onChange={(e) => onMapping({ ...mapping, balance: e.target.value })}>
            <option value="">(find it for me)</option>
            {headers.map((h) => <option key={h} value={h}>{h}</option>)}
          </select>
        </Field>
      </div>
    </div>
  )
}
