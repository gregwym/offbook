import { ArrowLeft } from 'lucide-react'
import type { MouseEvent } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { useOrigin } from '../lib/origin'

// BackLink stands over the title of a page that is one step inside another. It
// returns to the page the user came from as they left it, else opens `to`.
export function BackLink({ to, label }: { to: string; label: string }) {
  const origin = useOrigin()
  const navigate = useNavigate()
  const name = origin?.label ?? label
  const back = (e: MouseEvent) => {
    if (!origin || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    e.preventDefault()
    void navigate(-origin.steps)
  }
  return (
    <Link to={origin?.path ?? to} onClick={back} aria-label={`Back to ${name}`} className="link mb-2 inline-flex min-h-8 items-center gap-1.5 text-[0.8125rem]">
      <ArrowLeft size={15} /> {name}
    </Link>
  )
}
