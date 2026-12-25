import { ChevronLeft, ChevronRight } from 'lucide-react'
import { currentMonth, shiftMonth, shortMonth } from '../lib/month'

// MonthStepper steps back through earlier months (#577, #607).
// month null is the current month; "next" stops there.
export function MonthStepper({
  month,
  onChange,
  label,
  className = '',
  back = true,
}: {
  month: string | null
  onChange: (month: string | null) => void
  // Accessible name for the control group, e.g. "Budget month".
  label: string
  className?: string
  // False where there is no room for ThisMonth and it stands apart.
  back?: boolean
}) {
  const shown = month ?? currentMonth()
  const step = (delta: number) => {
    const next = shiftMonth(shown, delta)
    onChange(next >= currentMonth() ? null : next)
  }
  return (
    <nav aria-label={label} className={`flex items-center ${className}`}>
      <button type="button" className="icon-btn size-7.5" onClick={() => step(-1)} aria-label="Previous month">
        <ChevronLeft size={16} />
      </button>
      <span className="min-w-17 text-center text-[0.8125rem] font-medium text-body" aria-live="polite">
        {shortMonth(shown)}
      </span>
      <button type="button" className="icon-btn size-7.5" onClick={() => step(1)} disabled={month == null} aria-label="Next month">
        <ChevronRight size={16} />
      </button>
      {back && month && <ThisMonth onChange={onChange} className="ml-1.5" />}
    </nav>
  )
}

export const ThisMonth = ({ onChange, className = '' }: { onChange: (month: null) => void; className?: string }) => (
  <button type="button" onClick={() => onChange(null)} className={`link text-xs ${className}`}>This month</button>
)
