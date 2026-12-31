import type { ReactNode } from 'react'
import { ArrowUpRight } from 'lucide-react'
import { DetailLink } from './DetailLink'

type Detail = { label: string } & ({ to: string } | { onOpen: () => void })
// null keeps the control's room while the card is still loading.

// CardHeader names a card and holds its controls. Every card with more behind
// it opens that in one way: the icon in the top right corner. RowLink does the
// same for one row. Charts and rows themselves only show values.
export function CardHeader({ title, beside, pick, detail, children }: {
  title: ReactNode
  // Stays next to the title, such as a count.
  beside?: ReactNode
  // Stays in the top row at any width, such as a month.
  pick?: ReactNode
  detail?: Detail | null
  // In a narrow card these take a row of their own.
  children?: ReactNode
}) {
  const open = 'icon-btn card-open order-1 @min-[22.5rem]:order-2'
  return (
    <header className="@container">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2">
      <div className="flex min-h-8.5 min-w-0 flex-1 flex-wrap items-center gap-x-2.5 gap-y-1">
        <h2 className="card-title">{title}</h2>
        {beside}
      </div>
      {pick}
      {children && <div className="order-2 flex min-w-0 items-center gap-2 *:flex-1 @max-[22.5rem]:basis-full @min-[22.5rem]:order-1">{children}</div>}
      {detail === null
        ? <span aria-hidden="true" className={`${open} invisible`} />
        : detail && ('to' in detail
          ? <DetailLink to={detail.to} aria-label={detail.label} title={detail.label} className={open}><ArrowUpRight size={17} /></DetailLink>
          : <button type="button" onClick={detail.onOpen} aria-label={detail.label} title={detail.label} className={open}><ArrowUpRight size={17} /></button>)}
      </div>
    </header>
  )
}

// CardFoot is the last line of a card, such as its month and how many it holds.
export const CardFoot = ({ children }: { children: ReactNode }) => (
  <footer className="mt-auto pt-3">
    <div className="flex min-h-10 flex-wrap items-center justify-between gap-x-3 gap-y-1 border-t border-line pt-2 text-xs text-sub">{children}</div>
  </footer>
)
