import { ChevronDown, ChevronRight } from 'lucide-react'

// CategoryExpandButton opens one category group in place. It is its own button
// so expanding never selects a row, opens a transaction or changes a filter.
export function CategoryExpandButton({ expanded, name, onToggle, className = '' }: {
  expanded: boolean
  name: string
  onToggle: () => void
  className?: string
}) {
  return (
    <button
      type="button"
      aria-expanded={expanded}
      aria-label={`${expanded ? 'Collapse' : 'Expand'} ${name}`}
      onClick={onToggle}
      className={`icon-btn pointer-coarse:min-h-11 pointer-coarse:min-w-11 -ml-1.5 shrink-0 ${className}`}
    >
      {expanded
        ? <ChevronDown size={16} aria-hidden="true" />
        : <ChevronRight size={16} aria-hidden="true" />}
    </button>
  )
}

// CategoryExpandSpacer keeps rows that cannot expand aligned with the groups
// that can.
export function CategoryExpandSpacer({ className = '' }: { className?: string }) {
  return <span aria-hidden="true" className={`-ml-1.5 inline-block h-[2.125rem] w-[2.125rem] shrink-0 pointer-coarse:h-11 pointer-coarse:w-11 ${className}`} />
}
