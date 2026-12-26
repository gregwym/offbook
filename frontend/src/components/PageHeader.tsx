import { useEffect, useRef, type ReactNode } from 'react'
import { ReconnectBanner } from './ReconnectBanner'

// PageHeader opens every page: its title, one line of context, and the
// actions that belong to the whole page. The main action is the only filled
// button and comes last. A bank that stopped updating is named right below.
export function PageHeader({ title, sub, focus = false, pinned = false, children }: {
  title: ReactNode
  sub?: ReactNode
  // Moves focus to the title, so a screen reader starts where the page changed.
  focus?: boolean
  // Stays in view for as long as the box around the header does.
  pinned?: boolean
  children?: ReactNode
}) {
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => { if (focus) heading.current?.focus({ preventScroll: true }) }, [focus])
  return (
    <>
      <header className={`flex flex-wrap items-center ${pinned ? PINNED : 'mb-4 justify-between gap-x-4 gap-y-3 md:mb-5'}`}>
        <div className={pinned ? 'min-w-0 flex-1 basis-24' : 'min-w-0'}>
          <h1 ref={heading} tabIndex={focus ? -1 : undefined} className="page-title wrap-anywhere outline-none">{title}</h1>
          {sub && <div className={`text-sub ${pinned ? 'text-xs md:text-[0.8125rem]' : 'mt-1 text-[0.8125rem]'}`}>{sub}</div>}
        </div>
        {children && <div className={pinned ? 'contents' : 'flex min-w-0 flex-wrap items-center gap-2'}>{children}</div>}
      </header>
      <ReconnectBanner />
    </>
  )
}

// It lies over the cards and the phone's navigation, so that a sheet opened
// from it does too, and under the sheets of the page. On a phone it stops below
// the status bar and hides what scrolls behind that.
const PINNED = 'sticky top-[env(safe-area-inset-top)] z-40 -mt-2 mb-2 justify-end gap-x-2 gap-y-1 border-b border-line bg-canvas pb-1.5 pt-2 md:-mt-3 md:mb-4 md:pb-2.5 md:pt-3 max-md:before:fixed max-md:before:inset-x-0 max-md:before:top-0 max-md:before:h-[env(safe-area-inset-top)] max-md:before:bg-canvas'
