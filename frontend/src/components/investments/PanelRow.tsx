import type { ReactNode } from 'react'
import { DetailLink } from '../DetailLink'
import { ChevronRight } from 'lucide-react'

// PanelRow is one line of a list in a card or a detail: what it is on the left,
// its amount on the right. With `onOpen` or `to` the whole row leads on.
export function PanelRow({ icon, title, sub, value, onOpen, to, current }: {
  icon?: ReactNode
  title: ReactNode
  sub?: ReactNode
  value?: ReactNode
  onOpen?: () => void
  to?: string
  current?: boolean
}) {
  const look = 'group flex min-h-14 w-full items-center gap-3 py-2.5 text-left'
  const leads = onOpen != null || to != null
  const inside = (
    <>
      {icon}
      <span className="min-w-0 flex-1">
        <span className={`block font-medium text-ink wrap-anywhere ${leads ? 'group-hover:text-accent' : ''}`}>{title}</span>
        {sub && <span className="block text-xs text-sub">{sub}</span>}
      </span>
      <span className="text-right text-[0.8125rem] text-ink">{value}</span>
      {leads && <ChevronRight size={16} className="-mr-0.5 shrink-0 text-soft group-hover:text-accent" aria-hidden="true" />}
    </>
  )
  return (
    <li className="border-t border-line first:border-t-0">
      {to != null
        ? <DetailLink to={to} className={look}>{inside}</DetailLink>
        : onOpen
          ? <button type="button" onClick={onOpen} aria-current={current || undefined} className={look}>{inside}</button>
          : <div className={look}>{inside}</div>}
    </li>
  )
}
