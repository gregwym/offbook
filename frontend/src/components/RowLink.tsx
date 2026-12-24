import { Link } from 'react-router-dom'
import { ChevronRight } from 'lucide-react'

// RowLink is the one way from a row to what is behind it. The row itself only
// shows values, so reading it never leads away by accident.
export function RowLink({ to, onOpen, label }: { label: string } & ({ to: string; onOpen?: never } | { onOpen: () => void; to?: never })) {
  const icon = <ChevronRight size={16} />
  return to != null
    ? <Link to={to} aria-label={label} title={label} className="icon-btn -mr-1.5">{icon}</Link>
    : <button type="button" onClick={onOpen} aria-label={label} title={label} className="icon-btn -mr-1.5">{icon}</button>
}
