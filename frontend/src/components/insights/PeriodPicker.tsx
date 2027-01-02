import { useState } from 'react'
import { CalendarDays, Check, ChevronDown, ChevronLeft, ChevronRight } from 'lucide-react'
import { currentMonth, shiftMonth } from '../../lib/month'
import { INTERVALS, type Period, type PeriodChoice, choiceMonth, periodOf, PERIODS, stepMonthChoice } from '../../lib/period'
import { dayBefore } from '../../lib/spendingLink'
import { todayISO } from '../../lib/today'
import { useScopeStore } from '../../store/scopeStore'
import type { Scope } from '../../types/scope'
import { Field } from '../Field'
import { ModalShell } from '../ModalShell'

// PeriodPicker sets the days for the whole page. Its list says which days and
// steps each choice stands for. `start` is the first day with data. A choice
// of exactly one calendar month steps with arrows on either side of the button.
export function PeriodPicker({
  name = 'Analysis period',
  note,
  choice,
  period,
  start,
  onChange,
  label,
  onStep,
  stepNext = true,
}: {
  name?: string
  // Says how the page uses the days that are picked by hand.
  note?: string
  choice: PeriodChoice
  period: Period
  start?: string | null
  onChange: (choice: PeriodChoice) => void
  // Shown on the button instead of the choice's own name, for Budgets.
  label?: string
  // Always show the month arrows with this step. Without it, only a
  // single-month choice has arrows, and they pick the next month choice.
  onStep?: (delta: -1 | 1) => void
  stepNext?: boolean
}) {
  const [open, setOpen] = useState<{ book: Scope; kind: 'list' | 'custom' } | null>(null)
  const book = useScopeStore((s) => s.active)
  // An open list or unsaved custom days belong to the book they were opened
  // in; switching books leaves them behind without an effect.
  const shown = open?.book === book ? open.kind : null
  const setKind = (kind: 'list' | 'custom' | null) => setOpen(kind == null ? null : { book, kind })
  const current = label ?? PERIODS.find((p) => p.key === choice.key)!.label
  const day = todayISO()
  const month = choiceMonth(choice, day)
  const arrows = onStep != null || month != null
  const step = (delta: -1 | 1) => {
    if (onStep) {
      onStep(delta)
      return
    }
    const next = stepMonthChoice(choice, day, delta)
    if (next) onChange(next)
  }
  const nextDisabled = onStep != null ? !stepNext : month != null && shiftMonth(month, 1) > currentMonth()
  const apply = (next: PeriodChoice) => {
    setKind(null)
    onChange(next)
  }
  return (
    <>
      <span className="flex min-w-0 items-center gap-1">
        {arrows && (
          <button type="button" onClick={() => step(-1)} aria-label="Previous month" className="icon-btn shrink-0 size-8">
            <ChevronLeft size={16} aria-hidden="true" />
          </button>
        )}
        <button type="button" onClick={() => setKind('list')} aria-haspopup="dialog" aria-label={`${name}: ${current}`} className="btn min-w-0 max-w-full">
          <CalendarDays size={16} className="max-sm:hidden" aria-hidden="true" /> <span className="truncate">{current}</span> <ChevronDown size={14} className="text-sub" aria-hidden="true" />
        </button>
        {arrows && (
          <button type="button" onClick={() => step(1)} disabled={nextDisabled} aria-label="Next month" className="icon-btn shrink-0 size-8">
            <ChevronRight size={16} aria-hidden="true" />
          </button>
        )}
      </span>
      {shown === 'list' && (
        <ModalShell title={name} onClose={() => setKind(null)} dismissable>
          <ul className="sheet-body divide-y divide-line">
            {PERIODS.map(({ key, label }) => {
              const custom = key === 'custom'
              const days = custom ? (choice.key === 'custom' ? period : null) : periodOf({ key }, day, start)
              const chosen = key === choice.key
              return (
                <li key={key}>
                  <button
                    type="button"
                    aria-label={label}
                    aria-describedby={`period-${key}`}
                    aria-current={chosen || undefined}
                    onClick={() => (custom ? setKind('custom') : apply({ key }))}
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
      {shown === 'custom' && <CustomDays note={note} period={period} onClose={() => setKind(null)} onApply={(from, to) => apply({ key: 'custom', from, to })} />}
    </>
  )
}

function CustomDays({ note, period, onClose, onApply }: { note?: string; period: Period; onClose: () => void; onApply: (from: string, to: string) => void }) {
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
          {note && <p className="note col-span-2">{note}</p>}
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
