import { afterEach, expect, it, vi } from 'vitest'
import { forgetPlaces, keepScroll, visitPlace } from './keptScroll'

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

it('moves a page that stayed open only when it was still on its way to its place', () => {
  vi.useFakeTimers()
  leaveAt('open', 0, 1000)
  const { el, size } = box(200)
  const replaced = () => keepScroll('open', el, el, true)
  let stop = replaced()
  el.scrollTop = 150 // scrolled while the next figures are on their way
  vi.advanceTimersByTime(50)
  expect(el.scrollTop).toBe(150)
  stop()

  leaveAt('open', 400, 1000)
  keepScroll('open', el)()
  stop = replaced()
  size.height = 1000
  el.scrollTop = 0
  vi.advanceTimersByTime(50)
  expect(el.scrollTop).toBe(400)
  stop()
})

it('starts where it is when the address was not visited before', () => {
  const { el } = box(1000)
  el.scrollTop = 25
  keepScroll('new', el)()
  expect(el.scrollTop).toBe(25)
})

it('gives a tab the place its page was left at, and any other link a new one', () => {
  const first = visitPlace('a', '/insights', { back: false })
  expect(visitPlace('b', '/insights', { back: false, replaced: 'a' })).toBe(first)
  expect(visitPlace('c', '/reports', { back: true })).not.toBe(first)
  expect(visitPlace('d', '/insights', { back: true })).toBe(first)
  const fresh = visitPlace('e', '/insights', { back: false })
  expect(fresh).not.toBe(first)
  // The way back finds the first one again.
  expect(visitPlace('d', '/insights', { back: false })).toBe(first)
  forgetPlaces()
  expect(visitPlace('f', '/insights', { back: true })).toBe('f')
})
