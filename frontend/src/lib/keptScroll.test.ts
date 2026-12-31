import { afterEach, expect, it, vi } from 'vitest'
import { keepScroll } from './keptScroll'

function box(height: number) {
  const el = document.createElement('div')
  const size = { height }
  Object.defineProperty(el, 'scrollHeight', { get: () => size.height })
  return { el, size }
}

function leaveAt(key: string, top: number, height: number) {
  const { el } = box(height)
  const stop = keepScroll(key, el)
  el.scrollTop = top
  el.dispatchEvent(new Event('scroll'))
  stop()
}

afterEach(() => { vi.useRealTimers() })

it('holds the place until the content is as long as it was', () => {
  vi.useFakeTimers()
  leaveAt('long', 400, 1000)
  const { el, size } = box(200)
  const stop = keepScroll('long', el)
  el.scrollTop = 0 // the browser cannot scroll a page that is still short
  size.height = 1000
  vi.advanceTimersByTime(50)
  expect(el.scrollTop).toBe(400)
  el.scrollTop = 10
  vi.advanceTimersByTime(50)
  expect(el.scrollTop).toBe(10)
  stop()
})

it('holds the place while a page is still filling in, even when it is long enough', () => {
  vi.useFakeTimers()
  leaveAt('filling', 400, 1000)
  const page = document.createElement('div')
  page.setAttribute('data-filling', 'true')
  document.body.append(page)
  const { el, size } = box(1030) // placeholders are taller than the cards
  const stop = keepScroll('filling', el)
  el.scrollTop = 373 // the browser clamps it when the cards arrive
  size.height = 1000
  vi.advanceTimersByTime(50)
  expect(el.scrollTop).toBe(400)
  page.remove()
  vi.advanceTimersByTime(50)
  el.scrollTop = 10
  vi.advanceTimersByTime(50)
  expect(el.scrollTop).toBe(10)
  stop()
})

it('leaves the place alone once the user moves', () => {
  vi.useFakeTimers()
  leaveAt('moved', 400, 1000)
  const { el } = box(200)
  const stop = keepScroll('moved', el)
  window.dispatchEvent(new Event('wheel'))
  el.scrollTop = 30
  vi.advanceTimersByTime(100)
  expect(el.scrollTop).toBe(30)
  stop()
})

it('starts where it is when the address was not visited before', () => {
  const { el } = box(1000)
  el.scrollTop = 25
  keepScroll('new', el)()
  expect(el.scrollTop).toBe(25)
})
