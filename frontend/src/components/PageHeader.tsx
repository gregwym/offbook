import type { ReactNode } from 'react'

// PageHeader opens every page: its title, one line of context, and the
// actions that belong to the whole page. The main action is the only filled
// button and comes last.
export function PageHeader({ title, sub, children }: { title: ReactNode; sub?: ReactNode; children?: ReactNode }) {
  return (
    <header className="mb-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-3 md:mb-5">
      <div className="min-w-0">
        <h1 className="page-title">{title}</h1>
        {sub && <div className="mt-1 text-[0.8125rem] text-sub">{sub}</div>}
      </div>
      {children && <div className="flex min-w-0 flex-wrap items-center gap-2">{children}</div>}
    </header>
  )
}
