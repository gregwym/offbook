import type { ReactNode } from 'react'
import type { ImportRowStatus } from '../../types/transaction'

export function StatusTag({ status }: { status: ImportRowStatus }) {
  const styles: Record<ImportRowStatus, string> = {
    review: 'border-amber-300 bg-amber-50 text-amber-900',
    report: 'border-blue-200 bg-blue-50 text-blue-800',
    new: 'border-emerald-300 bg-emerald-50 text-emerald-800',
    duplicate: 'border-gray-300 bg-gray-50 text-gray-500',
    error: 'border-red-300 bg-red-50 text-red-700',
  }
  return <span className={`rounded-full border px-2 py-0.5 text-xs font-medium ${styles[status]}`}>{status === 'error' ? 'skipped' : status}</span>
}

export function Pill({ children, className }: { children: ReactNode; className: string }) {
  return <span className={`rounded-full border px-2.5 py-0.5 font-medium ${className}`}>{children}</span>
}
