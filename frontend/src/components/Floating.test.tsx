import { act, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { Floating } from './Floating'

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })

// A panel of 240 × 320 on a phone of 393 × 760.
function open(button: { left: number; right: number; top: number; bottom: number }, align?: 'end') {
  vi.stubGlobal('innerWidth', 393)
  vi.stubGlobal('innerHeight', 760)
  const view = Object.assign(new EventTarget(), { offsetTop: 0, height: 760 })
  vi.stubGlobal('visualViewport', view)
  vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(240)
  vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(320)
  const anchor = document.createElement('button')
  anchor.getBoundingClientRect = () => ({ ...button, width: button.right - button.left, height: button.bottom - button.top } as DOMRect)
  render(<Floating anchor={anchor} align={align} onAway={() => {}}>List</Floating>)
  return { style: screen.getByText('List').style, view }
}

it('stays on the screen when the button is too close to a side', () => {
  expect(open({ left: 35, right: 120, top: 400, bottom: 420 }, 'end').style.left).toBe('8px')
})

it('opens upward near the bottom', () => {
  const { style } = open({ left: 50, right: 200, top: 500, bottom: 530 })
  expect(style).toMatchObject({ left: '50px', top: '494px', transform: 'translateY(-100%)', maxHeight: '486px' })
})

// The keyboard leaves 300 of the 760 px, from 0 or scrolled down by 340.
const keyboard = (view: EventTarget, offsetTop: number) => {
  Object.assign(view, { offsetTop, height: 300 })
  act(() => { view.dispatchEvent(new Event('resize')) })
}

it('stays above the keyboard when the keyboard covers its button', () => {
  const { style, view } = open({ left: 50, right: 200, top: 500, bottom: 530 })
  keyboard(view, 0)
  // Its bottom is at 292, and it fills the visible part.
  expect(style).toMatchObject({ top: '292px', transform: 'translateY(-100%)', maxHeight: '284px' })
})

it('stays below the top when its button is scrolled off there', () => {
  const { style, view } = open({ left: 50, right: 200, top: 300, bottom: 330 })
  keyboard(view, 340)
  expect(style).toMatchObject({ top: '348px', transform: '', maxHeight: '284px' })
})

it('covers its button rather than leave no room for a choice', () => {
  const { style, view } = open({ left: 50, right: 200, top: 475, bottom: 505 })
  keyboard(view, 340)
  expect(style).toMatchObject({ top: '456px', transform: '', maxHeight: '176px' })
})
