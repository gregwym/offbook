import { useState } from 'react'
import { CalendarDays, Check, ChevronDown, ChevronRight } from 'lucide-react'
import { INTERVALS, type Period, type PeriodChoice, periodOf, PERIODS } from '../../lib/period'
import { dayBefore } from '../../lib/spendingLink'
import { todayISO } from '../../lib/today'
import { Field } from '../Field'
import { ModalShell } from '../ModalShell'

// PeriodPicker sets the days for the whole page. Its list says which days and
// steps each choice stands for. `start` is the first day with data.
export function PeriodPicker({ choice, period, start, onChange }: {
  choice: PeriodChoice
  period: Period
  start?: string | null
  onChange: (choice: PeriodChoice) => void
}) {
  const [open, setOpen] = useState<'list' | 'custom' | null>(null)
  const current = PERIODS.find((p) => p.key === choice.key)!.label
  const apply = (next: PeriodChoice) => {
    setOpen(null)
    onChange(next)
  }
  return (
    <>
      <button type="button" onClick={() => setOpen('list')} aria-haspopup="dialog" aria-label={`Analysis period: ${current}`} className="btn">
        <CalendarDays size={16} aria-hidden="true" /> {current} <ChevronDown size={14} className="text-sub" aria-hidden="true" />
      </button>
      {open === 'list' && (
        <ModalShell title="Analysis period" onClose={() => setOpen(null)} dismissable>
          <ul className="sheet-body divide-y divide-line">
            {PERIODS.map(({ key, label }) => {
              const custom = key === 'custom'
              const days = custom ? (choice.key === 'custom' ? period : null) : periodOf({ key }, todayISO(), start)
              const chosen = key === choice.key
              return (
                <li key={key}>
                  <button
                    type="button"
                    aria-label={label}
                    aria-describedby={`period-${key}`}
                    aria-current={chosen || undefined}
                    onClick={() => (custom ? setOpen('custom') : apply({ key }))}
                    className="flex min-h-14 w-full items-center gap-3 py-3 text-left"
                  >
                    <span className="min-w-0 flex-1">
                      <span className="block font-semibold text-ink">{label}</span>
                      <span id={`period-${key}`} className="block text-xs text-sub">{days ? `${days.label} · ${INTERVALS[days.interval].name}` : 'Choose the first and last day'}</span>
                    </span>
                    {chosen && <Check size={16} className="text-accent" aria-hidden="true" />}
                    {custom && <ChevronRight size={16} className="text-soft" aria-hidden="true" />}
                  </button>
                </li>
              )
            })}
          </ul>
        </ModalShell>
      )}
      {open === 'custom' && <CustomDays period={period} onClose={() => setOpen(null)} onApply={(from, to) => apply({ key: 'custom', from, to })} />}
    </>
  )
}

function CustomDays({ period, onClose, onApply }: { period: Period; onClose: () => void; onApply: (from: string, to: string) => void }) {
  const [from, setFrom] = useState(period.from)
  const [to, setTo] = useState(dayBefore(period.to))
  const max = todayISO()
  const wrong = !from || !to ? null : from > to ? 'The first day is after the last.' : to > max ? 'The last day is still to come.' : null
  return (
    <ModalShell look="dialog" title="Custom period" onClose={onClose}>
      <form onSubmit={(e) => { e.preventDefault(); onApply(from, to) }}>
        <div className="sheet-body grid grid-cols-2 gap-3">
          <Field label="From"><input type="date" required max={max} value={from} onChange={(e) => setFrom(e.target.value)} className="input w-full" /></Field>
          <Field label="To"><input type="date" required max={max} value={to} onChange={(e) => setTo(e.target.value)} className="input w-full" /></Field>
          {wrong && <p role="alert" className="col-span-2 text-xs text-loss">{wrong}</p>}
        </div>
        <div className="sheet-foot">
          <button type="button" onClick={onClose} className="btn">Cancel</button>
          <button type="submit" disabled={!from || !to || wrong != null} className="btn btn-primary">Apply</button>
        </div>
      </form>
    </ModalShell>
  )
}
