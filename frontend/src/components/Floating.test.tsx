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

it('opens upward near the bottom, and gives way to the keyboard', () => {
  const { style, view } = open({ left: 50, right: 200, top: 500, bottom: 530 })
  expect(style).toMatchObject({ left: '50px', top: 'auto', bottom: '266px', maxHeight: '' })
  // The keyboard leaves 300 px, scrolled so that the button is in the middle.
  Object.assign(view, { offsetTop: 340, height: 300 })
  act(() => { view.dispatchEvent(new Event('resize')) })
  expect(style).toMatchObject({ top: 'auto', maxHeight: '146px' })
})
