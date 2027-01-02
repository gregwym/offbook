import { useContext, useEffect, useRef, type ReactNode } from 'react'
import { ReconnectBanner } from './ReconnectBanner'
import { HeaderAvatarContext } from './headerAvatar'

// PageHeader carries the title, the page's own actions, the shared time
// control and the book switch. On a computer they share one row: title on the
// left, then the page's own buttons, the time and the switch fixed at the far
// right. When the row runs out of room the page's own buttons wrap first while
// time and switch stay together. On a phone there are three rows: title and
// avatar, the time and switch on one sticky row, then the page's own buttons.
// The header itself has display contents on a phone, so the sticky row sticks
// to the page scroll rather than to the short header box.
export function PageHeader({ title, sub, focus = false, pinned = false, time, scope, children }: {
  title: ReactNode
  sub?: ReactNode
  // Moves focus to the title, so a screen reader starts where the page changed.
  focus?: boolean
  // Stays in view for as long as the box around the header does (desktop).
  pinned?: boolean
  // The shared time control, shown next to the book switch.
  time?: ReactNode
  // The Personal / Household switch, fixed at the far right.
  scope?: ReactNode
  // The page's own actions.
  children?: ReactNode
}) {
  const heading = useRef<HTMLHeadingElement>(null)
  const avatar = useContext(HeaderAvatarContext)
  useEffect(() => { if (focus) heading.current?.focus({ preventScroll: true }) }, [focus])
  const hasControls = time != null || scope != null
  return (
    <>
      <header className={`${pinned ? 'md:sticky md:top-0 md:z-40 md:-mt-3 md:bg-canvas md:pb-2.5 md:pt-3' : ''} max-md:contents md:flex md:items-center md:gap-3`}>
        <div className="flex min-w-0 items-start justify-between gap-3 max-md:mb-1 md:flex-1 md:block">
          <div className="min-w-0 flex-1">
            <h1 ref={heading} tabIndex={focus ? -1 : undefined} className="page-title wrap-anywhere outline-none">{title}</h1>
            {sub && <div className="mt-1 text-[0.8125rem] text-sub md:mt-0.5 md:text-xs">{sub}</div>}
          </div>
          {avatar != null && <div className="shrink-0 md:hidden">{avatar}</div>}
        </div>
        {(hasControls || children != null) && (
          <div className="max-md:contents md:flex md:min-w-0 md:flex-row-reverse md:flex-wrap md:items-center md:justify-start md:gap-x-3 md:gap-y-2">
            {hasControls && (
              <div data-sticky-row="" className={`-mx-4 flex min-w-0 items-center gap-2 border-b border-line bg-canvas px-4 py-1 max-md:sticky max-md:top-[env(safe-area-inset-top)] max-md:z-40 max-md:mb-1 max-md:before:fixed max-md:before:inset-x-0 max-md:before:top-0 max-md:before:h-[env(safe-area-inset-top)] max-md:before:bg-canvas max-md:before:pointer-events-none md:static md:z-auto md:mx-0 md:shrink-0 md:justify-end md:border-0 md:bg-transparent md:px-0 md:py-0 ${time != null ? 'justify-between' : 'justify-end'}`}>
                {time != null && <div className="min-w-0 flex-1 md:flex-none">{time}</div>}
                {scope != null && <div className="shrink-0">{scope}</div>}
              </div>
            )}
            {children != null && (
              <div className="flex min-w-0 flex-wrap items-center gap-2 max-md:mb-4 md:justify-end">{children}</div>
            )}
          </div>
        )}
      </header>
      <ReconnectBanner />
    </>
  )
}
