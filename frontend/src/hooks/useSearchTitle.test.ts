import { afterEach, describe, expect, it } from 'vitest'
import { titleShowsSearch } from './useSearchTitle'

function titleBox(text: string, clientWidth: number, scrollWidth: number, boxLeft = 0) {
  const el = document.createElement('div')
  el.textContent = text
  Object.defineProperty(el, 'clientWidth', { configurable: true, value: clientWidth })
  Object.defineProperty(el, 'scrollWidth', { configurable: true, value: scrollWidth })
  el.getBoundingClientRect = () => ({
    left: boxLeft, right: boxLeft + clientWidth, top: 0, bottom: 20,
    width: clientWidth, height: 20, x: boxLeft, y: 0, toJSON: () => ({}),
  }) as DOMRect
  return el
}

const restores: Array<() => void> = []

function mockRangeAt(charWidth: number, boxLeft = 0) {
  const hadOwn = Object.prototype.hasOwnProperty.call(Range.prototype, 'getBoundingClientRect')
  const original = Range.prototype.getBoundingClientRect
  Range.prototype.getBoundingClientRect = function (this: Range) {
    const left = boxLeft + this.startOffset * charWidth
    const right = boxLeft + this.endOffset * charWidth
    return {
      left, right, top: 0, bottom: 16, width: right - left, height: 16,
      x: left, y: 0, toJSON: () => ({}),
    } as DOMRect
  }
  restores.push(() => {
    if (hadOwn) Range.prototype.getBoundingClientRect = original
    else Reflect.deleteProperty(Range.prototype, 'getBoundingClientRect')
  })
}

afterEach(() => { restores.splice(0).forEach((restore) => restore()) })

describe('titleShowsSearch', () => {
  it('accepts a long title that fits its column', () => {
    const el = titleBox('Monthly subscription renewal', 260, 224)
    expect(titleShowsSearch(el, 'Monthly subscription renewal')).toBe(true)
    expect(titleShowsSearch(el, 'renewal')).toBe(true)
  })

  it('keeps a hit visible on a truncated title when it sits before the ellipsis', () => {
    const el = titleBox('Example unusually long ordinary merchant title with award release near the end', 300, 680)
    mockRangeAt(8)
    expect(titleShowsSearch(el, 'Example unusually')).toBe(true)
    expect(titleShowsSearch(el, 'ordinary')).toBe(true)
    expect(titleShowsSearch(el, 'award release')).toBe(false)
  })

  it('rejects a hit hidden past the visible part of a truncated title', () => {
    const el = titleBox('Example unusually long ordinary merchant title with award release near the end', 200, 680)
    mockRangeAt(8)
    expect(titleShowsSearch(el, 'Example')).toBe(true)
    expect(titleShowsSearch(el, 'award release')).toBe(false)
    expect(titleShowsSearch(el, 'missing')).toBe(false)
  })
})
