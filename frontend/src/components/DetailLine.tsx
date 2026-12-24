import type { ReactNode } from 'react'

// DetailLine is one fact in a drawer: its name on the left, its value on the
// right. Lines stand in a <dl>.
export function DetailLine({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-6 py-2.5">
      <dt className="shrink-0 text-sub">{label}</dt>
      <dd className="min-w-0 text-right font-medium text-ink wrap-anywhere">{children}</dd>
    </div>
  )
}
