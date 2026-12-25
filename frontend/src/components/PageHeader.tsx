import { useEffect, useRef, type ReactNode } from 'react'
import { ReconnectBanner } from './ReconnectBanner'

// PageHeader opens every page: its title, one line of context, and the
// actions that belong to the whole page. The main action is the only filled
// button and comes last. A bank that stopped updating is named right below.
export function PageHeader({ title, sub, focus = false, children }: {
  title: ReactNode
  sub?: ReactNode
  // Moves focus to the title, so a screen reader starts where the page changed.
  focus?: boolean
  children?: ReactNode
}) {
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => { if (focus) heading.current?.focus({ preventScroll: true }) }, [focus])
  return (
    <>
      <header className="mb-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-3 md:mb-5">
        <div className="min-w-0">
          <h1 ref={heading} tabIndex={focus ? -1 : undefined} className="page-title wrap-anywhere outline-none">{title}</h1>
          {sub && <div className="mt-1 text-[0.8125rem] text-sub">{sub}</div>}
        </div>
        {children && <div className="flex min-w-0 flex-wrap items-center gap-2">{children}</div>}
      </header>
      <ReconnectBanner />
    </>
  )
}
