// Regression for #458: an unfiltered fetch that resolves after a filtered
// fetch must not overwrite the filtered list.
import { beforeEach, describe, expect, it } from 'vitest'
import { http, HttpResponse, delay } from 'msw'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import { useTransactionsStore } from './transactionsStore'
import * as fx from '../test/fixtures'

const API = '/api/v1'

describe('transactionsStore fetch ordering', () => {
  beforeEach(() => {
    resetStores()
    useTransactionsStore.setState({ filter: {}, page: 0, transactions: [], total: 0 })
  })

  it('ignores a slow superseded response', async () => {
    server.use(
      http.get(`${API}/transactions`, async ({ request }) => {
        const filtered = new URL(request.url).searchParams.get('search') === 'x'
        if (!filtered) {
          await delay(150)
          return HttpResponse.json({ data: fx.transactions, total: fx.transactions.length })
        }
        return HttpResponse.json({ data: [], total: 0 })
      }),
    )
    const s = useTransactionsStore.getState()
    const slow = s.fetch() // mount fetch, default filter
    s.setFilter({ search: 'x' }) // URL-seeded filter, resolves first
    await slow
    await new Promise((r) => setTimeout(r, 200))
    const st = useTransactionsStore.getState()
    expect(st.transactions).toEqual([])
    expect(st.total).toBe(0)
    expect(st.loading).toBe(false)
  })
})

describe('transactionsStore changes while the list loads', () => {
  // The server answers a list with the rows as they were when it was asked.
  let saved: Map<number, number | null>
  const rows = () => [...saved].map(([id, category_id]) => ({ ...fx.transactions[0], id, category_id: category_id ?? undefined }))
  const shown = () => useTransactionsStore.getState().transactions.map((t) => t.category_id ?? null)

  beforeEach(() => {
    resetStores()
    saved = new Map([[1, null], [2, null]])
    useTransactionsStore.setState({ filter: {}, page: 0, transactions: rows(), total: 2 })
    server.use(
      http.get(`${API}/transactions`, async () => {
        const data = rows()
        await delay(60)
        return HttpResponse.json({ data, total: 2 })
      }),
      http.patch(`${API}/transactions/:id`, async ({ params, request }) => {
        const { category_id } = (await request.json()) as { category_id: number }
        await delay(30)
        if (category_id === 99) return HttpResponse.json({ error: 'boom' }, { status: 500 })
        saved.set(Number(params.id), category_id)
        return HttpResponse.json({ data: rows().find((t) => t.id === Number(params.id)) })
      }),
    )
  })

  it('keeps a category chosen after the load began', async () => {
    const s = useTransactionsStore.getState()
    const load = s.fetch()
    await delay(20)
    await s.setCategory(1, 7)
    await load
    expect(shown()).toEqual([7, null])
  })

  it('keeps a category still being saved when the load begins', async () => {
    const s = useTransactionsStore.getState()
    const save = s.setCategory(1, 7)
    await Promise.all([save, s.fetch()])
    expect(shown()).toEqual([7, null])
  })

  it('puts back only the row that was not saved', async () => {
    const s = useTransactionsStore.getState()
    const failed = s.setCategory(1, 99).catch((e: unknown) => e)
    await s.setCategory(2, 7)
    expect(await failed).toBeInstanceOf(Error)
    expect(shown()).toEqual([null, 7])
  })

  it('loads the list again when the merchant\'s other rows followed', async () => {
    server.use(http.patch(`${API}/transactions/:id`, () => {
      saved.set(1, 7).set(2, 7)
      return HttpResponse.json({ data: rows()[0], followed: 1, receipt_id: 5 })
    }))
    const edit = await useTransactionsStore.getState().setCategory(1, 7)
    expect(edit).toEqual({ followed: 1, receipt_id: 5 })
    expect(shown()).toEqual([7, 7])
  })
})
