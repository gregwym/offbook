import type { ReactNode } from 'react'
import { subDecimal } from '../../lib/decimal'
import { quantityText } from '../../lib/money'
import type { ImportRowResult, ImportRowStatus } from '../../types/transaction'

const LABEL: Record<ImportRowStatus, string> = {
  review: 'waiting', report: 'balance', new: 'new', duplicate: 'in ledger', error: 'skipped',
}

export function StatusTag({ status }: { status: ImportRowStatus }) {
  const styles: Record<ImportRowStatus, string> = {
    review: 'badge-warn',
    report: 'badge-accent',
    new: 'badge-gain',
    duplicate: 'text-body',
    error: 'badge-loss',
  }
  return <span className={`badge ${styles[status]}`}>{LABEL[status]}</span>
}

export function Pill({ children, className }: { children: ReactNode; className: string }) {
  return <span className={`rounded-full border px-2.5 py-0.5 font-medium ${className}`}>{children}</span>
}

// ListedNote explains a trade of which the ledger has a part already.
export function ListedNote({ row, className = '' }: { row: ImportRowResult; className?: string }) {
  if (!row.listed) return null
  return <p className={`text-xs text-sub ${className}`}>The file has {quantityText(row.listed)}. Your ledger has {quantityText(subDecimal(row.listed, row.amount))} of them already, so this adds the rest.</p>
}
