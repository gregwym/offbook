import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { ArrowUpRight } from 'lucide-react'

type Detail = { label: string } & ({ to: string } | { onOpen: () => void })

// CardHeader names a card and holds its controls. Every card with more behind
// it opens that in one way: the icon in the top right corner. RowLink does the
// same for one row. Charts and rows themselves only show values.
export function CardHeader({ title, beside, detail, children }: {
  title: ReactNode
  // Stays next to the title on a phone, such as a month.
  beside?: ReactNode
  detail?: Detail
  children?: ReactNode
}) {
  const open = 'icon-btn card-open order-1 @md:order-2'
  return (
    <header className="@container">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2">
      <div className="flex min-h-8.5 min-w-0 flex-1 flex-wrap items-center gap-x-2.5 gap-y-1">
        <h2 className="card-title">{title}</h2>
        {beside}
      </div>
      {children && <div className="order-2 flex min-w-0 items-center gap-2 @max-md:basis-full @md:order-1">{children}</div>}
      {detail && ('to' in detail
        ? <Link to={detail.to} aria-label={detail.label} title={detail.label} className={open}><ArrowUpRight size={17} /></Link>
        : <button type="button" onClick={detail.onOpen} aria-label={detail.label} title={detail.label} className={open}><ArrowUpRight size={17} /></button>)}
      </div>
    </header>
  )
}
