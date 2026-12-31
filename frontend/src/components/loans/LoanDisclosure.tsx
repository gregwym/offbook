import { type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'

// LoanDisclosure is one full-width row that folds its content away until pressed.
export function LoanDisclosure({ id, title, summary, open, onToggle, children }: {
  id: string
  title: string
  summary?: ReactNode
  open: boolean
  onToggle: () => void
  children: ReactNode
}) {
  return (
    <div className="border-t border-line first:border-t-0">
      <button type="button" className="flex min-h-12 w-full items-center justify-between gap-3 py-3 text-left" aria-expanded={open} aria-controls={id} onClick={onToggle}>
        <span className="font-semibold text-ink">{title}</span>
        <span className="flex items-center gap-1 text-xs text-sub">
          {summary}
          <ChevronRight size={16} className={`shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} aria-hidden="true" />
        </span>
      </button>
      {open && <div id={id} className="pb-4">{children}</div>}
    </div>
  )
}
