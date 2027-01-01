import { beforeEach, describe, expect, it } from 'vitest'
import { delay, http, HttpResponse } from 'msw'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import { useAuthStore } from './authStore'
import { useCategoriesStore } from './categoriesStore'
import * as fx from '../test/fixtures'

const API = '/api/v1'
const cat = (id: number, name: string, extra: Record<string, unknown> = {}) => ({
  ...fx.categoryGroceries, id, name, slug: `cat-${id}`, user_id: 1, is_system: false, ...extra,
})
const names = () => useCategoriesStore.getState().categories.map((c) => c.name)

describe('categoriesStore live shared catalog', () => {
  beforeEach(() => {
    resetStores()
  })

  it('coalesces concurrent reads and revalidates a loaded catalog without clearing it', async () => {
    let calls = 0
    let release: (() => void) | undefined
    const gate = new Promise<void>((resolve) => { release = resolve })
    server.use(http.get(`${API}/categories`, async () => {
      calls += 1
      const current = calls === 1
        ? [cat(1, 'Food')]
        : [cat(1, 'Food'), cat(2, 'Cafe', { parent_id: 1, icon: 'landmark', color: '#3B82F6' })]
      if (calls === 1) await gate
      return HttpResponse.json({ data: current, total: current.length })
    }))

    const first = useCategoriesStore.getState().fetch()
    const second = useCategoriesStore.getState().fetch()
    await new Promise((resolve) => setTimeout(resolve, 10))
    expect(calls).toBe(1)
    release!()
    await Promise.all([first, second])
    expect(names()).toEqual(['Food'])

    const refresh = useCategoriesStore.getState().fetch()
    // The catalog already on screen stays until the new one arrives.
    expect(names()).toEqual(['Food'])
    expect(useCategoriesStore.getState().loading).toBe(false)
    expect(useCategoriesStore.getState().loaded).toBe(true)
    await refresh
    expect(names()).toEqual(['Food', 'Cafe'])
    expect(useCategoriesStore.getState().categories[1]).toMatchObject({ icon: 'landmark', color: '#3B82F6' })
    expect(calls).toBe(2)
  })

  it('re-reads on foreground once and keeps the last good list when a refresh fails', async () => {
    let calls = 0
    let fail = false
    server.use(http.get(`${API}/categories`, async () => {
      calls += 1
      await delay(10)
      if (fail) return new HttpResponse(null, { status: 500 })
      const data = calls === 1
        ? [cat(1, 'Food')]
        : [cat(1, 'Dinner'), cat(2, 'Cafe', { parent_id: 1 })]
      return HttpResponse.json({ data, total: data.length })
    }))

    await useCategoriesStore.getState().fetch()
    expect(calls).toBe(1)
    // A tab switch often fires both; they share one request.
    window.dispatchEvent(new Event('focus'))
    document.dispatchEvent(new Event('visibilitychange'))
    await useCategoriesStore.getState().fetch()
    expect(names()).toEqual(['Dinner', 'Cafe'])
    expect(calls).toBe(2)

    fail = true
    window.dispatchEvent(new Event('focus'))
    await useCategoriesStore.getState().fetch()
    expect(calls).toBe(3)
    expect(names()).toEqual(['Dinner', 'Cafe'])
    expect(useCategoriesStore.getState().error).toBeNull()
    expect(useCategoriesStore.getState().loaded).toBe(true)
  })

  it('clears cached categories on sign out and drops a response still in flight', async () => {
    server.use(
      http.get(`${API}/categories`, async () => {
        await delay(30)
        return HttpResponse.json({ data: [cat(1, 'Food')], total: 1 })
      }),
      http.post(`${API}/auth/signout`, () => new HttpResponse(null, { status: 204 })),
    )
    useCategoriesStore.setState({ categories: [cat(9, 'Old')], loaded: true })
    const late = useCategoriesStore.getState().fetch()
    await useAuthStore.getState().signout()
    expect(names()).toEqual([])
    expect(useCategoriesStore.getState().loaded).toBe(false)
    await late
    expect(names()).toEqual([])
    expect(useCategoriesStore.getState().loaded).toBe(false)
  })
})
