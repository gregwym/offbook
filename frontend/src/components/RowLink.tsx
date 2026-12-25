import { ChevronRight } from 'lucide-react'
import { DetailLink } from './DetailLink'

// RowLink is the one way from a row to what is behind it. In a list of things
// to open, `wide` makes the whole row press it: the row is `relative`, and its
// other controls lie above it with `relative z-1`.
export function RowLink({ to, onOpen, label, wide }: { label: string; wide?: boolean } & ({ to: string; onOpen?: never } | { onOpen: () => void; to?: never })) {
  const icon = <ChevronRight size={16} />
  const look = `icon-btn -mr-1.5 ${wide ? 'static after:absolute after:inset-0' : ''}`
  return to != null
    ? <DetailLink to={to} aria-label={label} title={label} className={look}>{icon}</DetailLink>
    : <button type="button" onClick={onOpen} aria-label={label} title={label} className={look}>{icon}</button>
}
