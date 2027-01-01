import { act, renderHook, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { apiClient } from '../api/client'
import { useAnswer } from '../hooks/useAnswer'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { resetStores, setHouseholdScope } from '../test/testUtils'
import { answerTo, checkShared, outdated, refresh } from './readCache'

beforeEach(resetStores)

// later is a read that answers when told to.
function later<T>() {
  const calls: { answer: (value: T) => void; fail: (error: unknown) => void }[] = []
  const read = vi.fn(() => new Promise<T>((answer, fail) => { calls.push({ answer, fail }) }))
  return { read, calls }
}

// write changes something on the server, as a form does.
const write = () => {
  server.use(http.patch('*/budgets/1', () => HttpResponse.json({ data: {} })))
  return act(async () => { await apiClient.patch('/budgets/1', {}) })
}

const comeBack = () => act(async () => {
  window.dispatchEvent(new Event('blur'))
  window.dispatchEvent(new Event('focus'))
  document.dispatchEvent(new Event('visibilitychange'))
})

const refusal = (status: number) => Object.assign(new Error('refused'), { isAxiosError: true, response: { status } })

const spend = 'personal/spend'

describe('one read', () => {
  it('serves everyone who asks for the same while it is on its way', async () => {
    const { read, calls } = later<number>()
    const a = renderHook(() => useAnswer(spend, read))
    const b = renderHook(() => useAnswer(spend, read))
    expect(a.result.current).toMatchObject({ data: undefined, loading: true })
    await act(async () => calls[0].answer(1))
    expect(read).toHaveBeenCalledTimes(1)
    expect(a.result.current.data).toBe(1)
    expect(b.result.current.data).toBe(1)
  })

  it('shows the last answer at once on the next visit and then the new one', async () => {
    const { read, calls } = later<number>()
    const first = renderHook(() => useAnswer(spend, read))
    await act(async () => calls[0].answer(1))
    first.unmount()
    const { result } = renderHook(() => useAnswer(spend, read))
    expect(result.current).toMatchObject({ data: 1, loading: true })
    expect(outdated(result.current)).toBe(false)
    await act(async () => calls[1].answer(2))
    expect(result.current).toMatchObject({ data: 2, loading: false })
  })

  it('keeps what was there when an update fails, and drops what may no longer be seen', async () => {
    const { read, calls } = later<number>()
    const { result } = renderHook(() => useAnswer(spend, read))
    await act(async () => calls[0].answer(1))
    act(() => { void result.current.reload() })
    await act(async () => calls[1].fail(new Error('offline')))
    expect(result.current).toMatchObject({ data: 1, loading: false })
    expect(result.current.error).toBeTruthy()
    act(() => { void result.current.reload() })
    await act(async () => calls[2].fail(refusal(403)))
    expect(result.current.data).toBeUndefined()
  })
})

describe('after a change made here', () => {
  it('reads what is on screen again and marks the old figures until then', async () => {
    const { read, calls } = later<number>()
    const { result } = renderHook(() => useAnswer(spend, read))
    await act(async () => calls[0].answer(1))
    await write()
    expect(read).toHaveBeenCalledTimes(2)
    expect(outdated(result.current)).toBe(true)
    await act(async () => calls[1].answer(2))
    expect(result.current).toMatchObject({ data: 2, current: true })
  })

  it('never takes an answer that was asked for before the change', async () => {
    const { read, calls } = later<number>()
    const { result } = renderHook(() => useAnswer(spend, read))
    await write()
    expect(read).toHaveBeenCalledTimes(2)
    await act(async () => calls[1].answer(2))
    await act(async () => calls[0].answer(1))
    expect(result.current.data).toBe(2)
  })

  it('asks only once when the page reloads by itself too', async () => {
    const { read, calls } = later<number>()
    const { result } = renderHook(() => useAnswer(spend, read))
    await act(async () => calls[0].answer(1))
    await write()
    act(() => { void result.current.reload() })
    expect(read).toHaveBeenCalledTimes(2)
  })
})

describe('two devices', () => {
  it('reads the page on screen once again when the user comes back to it', async () => {
    const { read, calls } = later<number>()
    const other = later<number>()
    const left = renderHook(() => useAnswer('personal/other', other.read))
    left.unmount()
    const { result } = renderHook(() => useAnswer(spend, read))
    await act(async () => calls[0].answer(1))
    await comeBack()
    expect(read).toHaveBeenCalledTimes(2)
    expect(other.read).toHaveBeenCalledTimes(1)
    expect(result.current.data).toBe(1)
    await act(async () => calls[1].answer(5))
    expect(result.current.data).toBe(5)
  })
})

describe('another user', () => {
  it('leaves nothing behind when the session ends, not even an answer on its way', async () => {
    const { read, calls } = later<number>()
    await act(async () => {
      const first = refresh(spend, read)
      calls[0].answer(1)
      await first
    })
    const late = refresh(spend, read)
    act(() => useAuthStore.setState({ user: null }))
    expect(answerTo(spend).data).toBeUndefined()
    calls[1].answer(2)
    await expect(late).rejects.toThrow()
    expect(answerTo(spend).data).toBeUndefined()
  })
})

describe('the household', () => {
  const shared = (rows: unknown[]) =>
    server.use(http.get('*/dashboard/accounts', () => HttpResponse.json({ data: rows, total: rows.length })))
  const total = 'household/net-worth'

  const open = async () => {
    setHouseholdScope(1)
    shared(fx.accountBalances)
    checkShared()
    await waitFor(() => expect(answerTo('household/accounts').data).toBeDefined())
    const { read, calls } = later<number>()
    const page = renderHook(() => useAnswer(total, read))
    await act(async () => calls[0].answer(900))
    page.unmount()
    return { read, calls }
  }

  it('keeps its figures while the same accounts are shared', async () => {
    await open()
    await act(async () => { checkShared() })
    await waitFor(() => expect(answerTo('household/accounts').loading).toBe(false))
    expect(answerTo(total).data).toBe(900)
  })

  it.each([
    ['an account is no longer shared', []],
    ['an account shares less than before', [{ ...fx.accountBalances[0], visibility: 'reports_only' }]],
  ])('drops every earlier figure when %s, also with the page open', async (_, rows) => {
    const { read, calls } = await open()
    const { result } = renderHook(() => useAnswer(total, read))
    await act(async () => calls[1].answer(900))
    shared(rows)
    await act(async () => { checkShared() })
    await waitFor(() => expect(result.current.data).toBeUndefined())
    await act(async () => calls.at(-1)!.answer(0))
    expect(result.current.data).toBe(0)
  })

  it('goes when the user leaves it, and the own book stays', async () => {
    await open()
    await act(async () => { await refresh(spend, () => Promise.resolve(7)) })
    act(() => useScopeStore.setState({ householdId: null }))
    expect(answerTo(total).data).toBeUndefined()
    expect(answerTo(spend).data).toBe(7)
  })
})
