import { ArrowLeft } from 'lucide-react'
import { Link } from 'react-router-dom'

// BackLink stands over the title of a page that is one step inside another.
export function BackLink({ to, label }: { to: string; label: string }) {
  return (
    <Link to={to} aria-label={`Back to ${label}`} className="link mb-2 inline-flex min-h-8 items-center gap-1.5 text-[0.8125rem]">
      <ArrowLeft size={15} /> {label}
    </Link>
  )
}
