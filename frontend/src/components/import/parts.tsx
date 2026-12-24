import type { ReactNode } from 'react'
import type { ImportRowStatus } from '../../types/transaction'

export function StatusTag({ status }: { status: ImportRowStatus }) {
  const styles: Record<ImportRowStatus, string> = {
    review: 'badge-warn',
    report: 'badge-accent',
    new: 'badge-gain',
    duplicate: 'text-body',
    error: 'badge-loss',
  }
  return <span className={`badge ${styles[status]}`}>{status === 'error' ? 'skipped' : status}</span>
}

export function Pill({ children, className }: { children: ReactNode; className: string }) {
  return <span className={`rounded-full border px-2.5 py-0.5 font-medium ${className}`}>{children}</span>
}
