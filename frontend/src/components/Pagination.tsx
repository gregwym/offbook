import { useEffect, useLayoutEffect, useRef } from 'react'
import { ChevronsLeft, ChevronsRight } from 'lucide-react'

type Props = {
  page: number
  pages: number
  onPage: (page: number) => void
  loading: boolean
  range?: string
}

export function Pagination({ page, pages, onPage, loading, range }: Props) {
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (input.current) input.current.value = ''
  }, [page])
  useLayoutEffect(() => {
    const field = input.current
    if (!loading && field && field === document.activeElement) {
      field.scrollIntoView?.({ block: 'nearest' })
    }
  }, [loading])
  if (pages <= 1 && page === 0) return null

  const last = pages - 1
  const jump = pages > 6 ? 5 : 2
  const button = 'inline-flex min-h-10 min-w-10 items-center justify-center rounded border border-gray-300 px-2 hover:bg-gray-50 disabled:opacity-40'
  const go = () => {
    const field = input.current
    if (!field?.reportValidity()) return
    const target = field.valueAsNumber - 1
    if (target !== page) onPage(target)
    field.value = ''
  }

  return (
    <nav aria-label="Pagination" className="mt-3 flex flex-wrap items-center justify-center gap-2 text-sm sm:justify-end">
      <div className="flex flex-wrap items-center justify-center gap-1">
        <button type="button" className={button} aria-label="First page" disabled={page === 0} onClick={() => onPage(0)}>
          <ChevronsLeft size={16} />
        </button>
        {pages > 3 && <button type="button" className={button} aria-label={`Back ${jump} pages`} disabled={page === 0}
          onClick={() => onPage(Math.max(0, page - jump))}>−{jump}</button>}
        <button type="button" className={button} disabled={page === 0} onClick={() => onPage(page - 1)}>Prev</button>
        <button type="button" className={button} disabled={page >= last} onClick={() => onPage(page + 1)}>Next</button>
        {pages > 3 && <button type="button" className={button} aria-label={`Forward ${jump} pages`} disabled={page >= last}
          onClick={() => onPage(Math.min(last, page + jump))}>+{jump}</button>}
        <button type="button" className={button} aria-label="Last page" disabled={page >= last} onClick={() => onPage(last)}>
          <ChevronsRight size={16} />
        </button>
      </div>
      <div className="flex flex-wrap items-center justify-center gap-2">
        <div aria-live="polite" className="text-center text-gray-600">
          <span>Page {page + 1} / {Math.max(pages, page + 1)}</span>
          {range && <div className="text-xs">{range}</div>}
        </div>
        <input ref={input} type="number" inputMode="numeric" form="" required min={1} max={pages}
          aria-label="Go to page" placeholder="Page" className="min-h-10 w-20 scroll-my-2 rounded border border-gray-300 px-2"
          onKeyDown={(event) => {
            if (event.key === 'Enter') {
              event.preventDefault()
              go()
            }
          }} />
        <button type="button" className={button} onClick={go}>Go</button>
      </div>
    </nav>
  )
}
