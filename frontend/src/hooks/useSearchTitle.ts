import { useLayoutEffect, useRef, useState } from 'react'

const escapeRegExp = (value: string) => value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

function hasSearchTerm(title: string, term: string): boolean {
  return term !== '' && new RegExp(escapeRegExp(term), 'i').test(title)
}

function titleTextNode(el: HTMLElement): Text | null {
  const first = el.firstChild
  return first && first.nodeType === Node.TEXT_NODE ? first as Text : null
}

function ellipsisReserve(style: CSSStyleDeclaration): number {
  const fallback = Number.parseFloat(style.fontSize) || 16
  if (typeof OffscreenCanvas === 'undefined') return fallback
  const context = new OffscreenCanvas(1, 1).getContext('2d')
  if (!context) return fallback
  context.font = `${style.fontStyle} ${style.fontWeight} ${style.fontSize} ${style.fontFamily}`
  return context.measureText('…').width || fallback
}

// titleShowsSearch says whether the rendered single-line title already shows
// the search term. A title that fits shows all of it; a clipped one shows a
// hit only while the whole hit ends before the ellipsis takes its room.
export function titleShowsSearch(el: HTMLElement, term: string): boolean {
  const wanted = term.trim()
  if (!wanted || !hasSearchTerm(el.textContent ?? '', wanted)) return false
  // Without layout (unit tests or server rendering) a title has no measured width.
  if (el.clientWidth === 0) return true
  if (el.scrollWidth <= el.clientWidth + 1) return true
  const node = titleTextNode(el)
  if (!node) return false
  const style = window.getComputedStyle(el)
  const box = el.getBoundingClientRect()
  const borderLeft = Number.parseFloat(style.borderLeftWidth) || 0
  const paddingLeft = Number.parseFloat(style.paddingLeft) || 0
  const paddingRight = Number.parseFloat(style.paddingRight) || 0
  const left = box.left + borderLeft + paddingLeft
  const right = box.left + borderLeft + el.clientWidth - paddingRight
  // Clipped text ends with an ellipsis; a hit that runs under it is not fully
  // readable, so only count a hit ending before the room the ellipsis needs.
  const visibleRight = right - ellipsisReserve(style)
  const pattern = new RegExp(escapeRegExp(wanted), 'gi')
  const range = document.createRange()
  for (const match of (el.textContent ?? '').matchAll(pattern)) {
    const at = match.index
    if (at == null) continue
    const end = at + match[0].length
    range.setStart(node, at)
    range.setEnd(node, end)
    const hit = range.getBoundingClientRect()
    if (hit.width > 0 && hit.left >= left - 0.5 && hit.right <= visibleRight + 0.5) return true
  }
  return false
}

// useSearchTitle keeps whether the row's visible title already shows the hit in
// step with its actual column width, including selection mode and font load.
export function useSearchTitle(title: string, search: string | undefined) {
  const titleRef = useRef<HTMLDivElement>(null)
  const term = search?.trim() ?? ''
  const titleHasTerm = hasSearchTerm(title, term)
  const [revealed, setRevealed] = useState(titleHasTerm)
  useLayoutEffect(() => {
    const el = titleRef.current
    if (!el || !titleHasTerm) {
      setRevealed(false)
      return
    }
    let live = true
    const measure = () => {
      if (!live) return
      const next = titleShowsSearch(el, term)
      setRevealed((previous) => (previous === next ? previous : next))
    }
    measure()
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(measure)
    observer?.observe(el)
    void document.fonts?.ready?.then(measure, () => {})
    return () => {
      live = false
      observer?.disconnect()
    }
  }, [title, term, titleHasTerm])
  return { titleRef, shownTitle: revealed ? title : '' }
}
