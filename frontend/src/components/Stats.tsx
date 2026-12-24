import type { ReactNode } from 'react'

// Stats is a line of figures. On a phone each takes its own line, name on the
// left, so a long amount never squeezes.
export function Stats({ label, children }: { label: string; children: ReactNode }) {
  return <dl aria-label={label} className="grid gap-y-2.5 sm:grid-flow-col sm:auto-cols-fr sm:gap-x-6">{children}</dl>
}

export function Stat({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="flex min-w-0 items-baseline justify-between gap-3 sm:block sm:border-l sm:border-line sm:pl-6 sm:first:border-l-0 sm:first:pl-0">
      <dt className="text-[0.8125rem] text-sub">{label}</dt>
      <dd className="min-w-0 text-right text-base font-semibold tracking-tight text-ink wrap-anywhere sm:mt-1 sm:text-left sm:text-xl">{children}</dd>
    </div>
  )
}
