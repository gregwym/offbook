import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useFlash } from './useFlash'

describe('useFlash', () => {
  beforeEach(() => { vi.useFakeTimers() })
  afterEach(() => { vi.useRealTimers() })

  it('shows a notice for the whole time, counted again for the next one', () => {
    const { result } = renderHook(() => useFlash<string>(1000))
    act(() => result.current[1]('Saved'))
    act(() => { vi.advanceTimersByTime(900) })
    act(() => result.current[1]('Saved'))
    act(() => { vi.advanceTimersByTime(900) })
    expect(result.current[0]).toBe('Saved')
    act(() => { vi.advanceTimersByTime(100) })
    expect(result.current[0]).toBeNull()
  })

  it('leaves nothing waiting when the page goes away, before or after the save', () => {
    const { result, unmount } = renderHook(() => useFlash<string>(1000))
    act(() => result.current[1]('Saved'))
    expect(vi.getTimerCount()).toBe(1)
    unmount()
    expect(vi.getTimerCount()).toBe(0)
    act(() => result.current[1]('Saved'))
    expect(vi.getTimerCount()).toBe(0)
  })
})
