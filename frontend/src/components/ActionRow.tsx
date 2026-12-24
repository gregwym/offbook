import type { ReactNode } from 'react'
import { ChevronRight, type LucideIcon } from 'lucide-react'

// ActionRow is one thing to do from a drawer, as a full-width row.
export function ActionRow({ icon: Icon, title, sub, label, disabled, onClick }: {
  icon: LucideIcon
  title: ReactNode
  sub?: ReactNode
  label?: string
  disabled?: boolean
  onClick: () => void
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      aria-label={label}
      className="group flex min-h-15 w-full items-center gap-3 border-b border-line py-2.5 text-left last:border-b-0 disabled:opacity-45"
    >
      <span className="grid size-9 shrink-0 place-items-center rounded-md bg-tint text-accent"><Icon size={17} /></span>
      <span className="min-w-0 flex-1">
        <span className="block font-semibold text-ink group-hover:text-accent">{title}</span>
        {sub && <span className="block text-xs text-sub">{sub}</span>}
      </span>
      <ChevronRight size={16} className="shrink-0 text-soft" />
    </button>
  )
}
