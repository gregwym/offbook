import type { ReactNode } from 'react'
import { Check } from 'lucide-react'

// SettingsCard is one section of Settings: its name, what it is for, and a
// short word when a change was saved.
export function SettingsCard({ title, sub, saved, action, children }: {
  title: string
  sub?: ReactNode
  saved?: string | null
  action?: ReactNode
  children: ReactNode
}) {
  return (
    <section aria-label={title} className="card card-pad">
      <header className="flex min-h-8.5 items-center justify-between gap-2.5">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
          <h2 className="card-title">{title}</h2>
          {saved && <span role="status" className="inline-flex items-center gap-1 text-xs text-gain"><Check size={14} /> {saved}</span>}
        </div>
        {action}
      </header>
      {sub && <p className="mt-1 text-[0.8125rem] text-sub">{sub}</p>}
      <div className="mt-4">{children}</div>
    </section>
  )
}
