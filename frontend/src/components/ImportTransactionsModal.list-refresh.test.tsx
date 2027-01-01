import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { delay, http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router-dom'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import * as fx from '../test/fixtures'
import { ImportTransactionsModal } from './ImportTransactionsModal'
import { AccountImports } from './accounts/AccountImports'
import type { ImportJob, ImportSummary } from '../types/transaction'

beforeEach(() => { resetStores() })

const API = '/api/v1'

function renderModal() {
  return render(
    <MemoryRouter>
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} onUndone={vi.fn()} />
    </MemoryRouter>,
  )
}

function job(id: number, fileName: string, extra: Partial<ImportJob> = {}): ImportJob {
  return {
    id, account_id: fx.account1.id, status: 'extracted', phase: 'preview', source: 'pdf', file_name: fileName,
    dispatch_state: 'received', rows_total: 3, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:01Z',
    ...extra,
  }
}

const reading = (id: number, fileName: string) => job(id, fileName, {
  status: 'processing', phase: 'extracting', rows_total: 0, summary: { state: 'reading', new_count: 0 } as ImportSummary,
})

const readySummary = (date: string, more: Partial<ImportSummary> = {}): ImportSummary => ({
  state: 'ready', statement_date: date, period_start: date.slice(0, 8) + '01', period_end: date,
  new_count: 4, closing_balance: '-398500', currency: 'USD', ...more,
})

function preview(extra: Record<string, unknown> = {}) {
  return {
    version: 'v1', committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
    total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
    rows: [{ line: 1, page: 1, date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new' as const, confidence: 0.95, needs_review: false }],
    ...extra,
  }
}

const pdf = (name: string) => new File([name], name, { type: 'application/pdf' })

describe('ImportTransactionsModal list refresh (#1251)', () => {
  it('keeps every row reading until each finishes, without closing, then stops asking', async () => {
    const files: Record<number, string> = {}
    const polls: Record<number, number> = {}
    let listCalls = 0
    let uploads = 0
    server.use(
      http.get(`${API}/imports`, () => {
        listCalls++
        return HttpResponse.json({ data: [], total: 0, active: [], failed: [] })
      }),
      http.post(`${API}/imports`, async ({ request }) => {
        const form = await request.formData()
        const file = form.get('file') as File
        const id = 300 + (++uploads)
        files[id] = file.name
        polls[id] = 0
        return HttpResponse.json({ data: reading(id, file.name) }, { status: 202 })
      }),
      http.get(`${API}/imports/:id`, ({ params }) => {
        const id = Number(params.id)
        const n = (polls[id] = (polls[id] ?? 0) + 1)
        const name = files[id]
        if (id === 301 && n >= 2) return HttpResponse.json({ data: { ...job(id, name, { summary: readySummary('2026-01-16') }), preview: preview() } })
        if (id === 302 && n >= 2) return HttpResponse.json({ data: { ...job(id, name, { summary: { state: 'needs_look', reason: 'Rows are 12.00 off the statement total.', statement_date: '2026-02-16', new_count: 0, currency: 'USD' } as ImportSummary }), preview: preview() } })
        if (id === 303 && n >= 3) return HttpResponse.json({ data: { ...job(id, name, { summary: readySummary('2026-03-16') }), preview: preview() } })
        return HttpResponse.json({ data: reading(id, name) })
      }),
    )
    const { container, unmount } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('a.pdf'), pdf('b.pdf'), pdf('c.pdf')] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send 3 files to api\.openai\.com/ }))
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    await waitFor(() => expect(within(list).getAllByText('Reading…')).toHaveLength(3))
    expect(screen.getByRole('button', { name: 'Import 0 statements' })).toBeDisabled()

    // The first questions say every file is still reading; the next ones finish in turn.
    await waitFor(() => expect(screen.getByRole('button', { name: 'a.pdf · Ready' })).toBeVisible(), { timeout: 6000 })
    expect(within(list).getByRole('button', { name: 'b.pdf · Needs a look' })).toBeVisible()
    expect(within(list).getByRole('button', { name: 'c.pdf · Reading…' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Import 1 statement' })).toBeEnabled()
    await waitFor(() => expect(screen.getByRole('button', { name: 'c.pdf · Ready' })).toBeVisible(), { timeout: 6000 })
    expect(screen.getByRole('button', { name: 'Import 2 statements' })).toBeEnabled()
    expect(within(list).getByText('Rows are 12.00 off the statement total.')).toBeVisible()

    // The whole list was read once, when the window opened; only the reading ids are asked after.
    expect(listCalls).toBe(1)
    const asked = Object.values(polls).reduce((a, b) => a + b, 0)
    await new Promise((resolve) => setTimeout(resolve, 2300))
    expect(Object.values(polls).reduce((a, b) => a + b, 0)).toBe(asked)
    unmount()
    await new Promise((resolve) => setTimeout(resolve, 2300))
    expect(Object.values(polls).reduce((a, b) => a + b, 0)).toBe(asked)
  }, 20000)

  it('keeps the other rows updating when one question fails and shows why one read failed', async () => {
    const polls: Record<number, number> = {}
    let uploads = 0
    const names: Record<number, string> = {}
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [], failed: [] })),
      http.post(`${API}/imports`, async ({ request }) => {
        const file = (await request.formData()).get('file') as File
        const id = 310 + (++uploads)
        names[id] = file.name
        polls[id] = 0
        return HttpResponse.json({ data: reading(id, file.name) }, { status: 202 })
      }),
      http.get(`${API}/imports/311`, () => {
        polls[311]++
        if (polls[311] === 1) return HttpResponse.error()
        return HttpResponse.json({ data: { ...job(311, names[311], { summary: readySummary('2026-01-16') }), preview: preview() } })
      }),
      http.get(`${API}/imports/312`, () => {
        polls[312]++
        return HttpResponse.json({ data: job(312, names[312], {
          status: 'failed', phase: 'failed', error_code: 'incomplete',
          error_message: 'The statement ended before the total.', summary: { state: 'failed', new_count: 0 } as ImportSummary,
        }) })
      }),
      http.get(`${API}/imports/313`, () => {
        polls[313]++
        return HttpResponse.json({ data: { ...job(313, names[313], { summary: readySummary('2026-03-16') }), preview: preview() } })
      }),
    )
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('a.pdf'), pdf('b.pdf'), pdf('c.pdf')] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send 3 files/ }))
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    await waitFor(() => expect(screen.getByRole('button', { name: 'c.pdf · Ready' })).toBeVisible(), { timeout: 4000 })
    expect(within(list).getByRole('button', { name: 'b.pdf · Could not be read' })).toBeVisible()
    expect(within(list).getByText('The statement ended before the total.')).toBeVisible()
    // The failed question did not stop the others, and the next round asks again.
    await waitFor(() => expect(screen.getByRole('button', { name: 'a.pdf · Ready' })).toBeVisible(), { timeout: 4000 })
    expect(polls[311]).toBeGreaterThanOrEqual(2)
    expect(screen.getByRole('button', { name: 'Import 2 statements' })).toBeEnabled()
  }, 12000)

  it('stops asking for rows once the window closes while they are still reading', async () => {
    const polls: Record<number, number> = {}
    let uploads = 0
    const names: Record<number, string> = {}
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [], failed: [] })),
      http.post(`${API}/imports`, async ({ request }) => {
        const file = (await request.formData()).get('file') as File
        const id = 320 + (++uploads)
        names[id] = file.name
        return HttpResponse.json({ data: reading(id, file.name) }, { status: 202 })
      }),
      http.get(`${API}/imports/:id`, ({ params }) => {
        const id = Number(params.id)
        polls[id] = (polls[id] ?? 0) + 1
        return HttpResponse.json({ data: reading(id, names[id]) })
      }),
    )
    const { container, unmount } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('one.pdf'), pdf('two.pdf')] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send 2 files/ }))
    await waitFor(() => expect(Object.values(polls).reduce((a, b) => a + b, 0)).toBeGreaterThanOrEqual(2), { timeout: 4000 })
    unmount()
    const asked = Object.values(polls).reduce((a, b) => a + b, 0)
    await new Promise((resolve) => setTimeout(resolve, 2300))
    expect(Object.values(polls).reduce((a, b) => a + b, 0)).toBe(asked)
  }, 10000)

  it('keeps updating statements that were still reading when the window is opened again', async () => {
    const old = reading(331, 'old.pdf')
    const older = reading(332, 'older.pdf')
    const polls: Record<number, number> = { 331: 0, 332: 0 }
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [old, older], failed: [] })),
      http.get(`${API}/imports/331`, () => {
        polls[331]++
        return HttpResponse.json({ data: { ...job(331, 'old.pdf', { summary: readySummary('2026-02-16') }), preview: preview() } })
      }),
      http.get(`${API}/imports/332`, () => {
        polls[332]++
        return HttpResponse.json({ data: { ...job(332, 'older.pdf', { summary: { state: 'needs_look', reason: 'Choose its asset type.', statement_date: '2026-01-16', new_count: 1, currency: 'USD' } as ImportSummary }), preview: preview() } })
      }),
    )
    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    expect(within(list).getAllByText('Reading…')).toHaveLength(2)
    await waitFor(() => expect(within(list).getByRole('button', { name: 'old.pdf · Ready' })).toBeVisible(), { timeout: 6000 })
    expect(within(list).getByRole('button', { name: 'older.pdf · Needs a look' })).toBeVisible()
    expect(within(list).getByText('Choose its asset type.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Import 1 statement' })).toBeEnabled()
  }, 8000)

  it('drops a reading row discarded elsewhere and shows one saved elsewhere as imported', async () => {
    const dropped = reading(342, 'dropped.pdf')
    const saved = reading(341, 'saved.pdf')
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [saved, dropped], failed: [] })),
      http.get(`${API}/imports/341`, () => HttpResponse.json({ data: job(341, 'saved.pdf', { status: 'completed', phase: 'completed' }) })),
      http.get(`${API}/imports/342`, () => HttpResponse.json({ data: { ...job(342, 'dropped.pdf', { status: 'failed', phase: 'failed', error_code: 'discarded', error_message: 'Preview discarded by the user.' }), discarded_at: '2026-07-01T00:00:02Z' } })),
    )
    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    expect(within(list).getAllByText('Reading…')).toHaveLength(2)
    await waitFor(() => expect(within(list).getByRole('button', { name: 'saved.pdf · Imported' })).toBeVisible(), { timeout: 4000 })
    await waitFor(() => expect(within(list).queryByText('dropped.pdf')).toBeNull())
    expect(screen.queryByText('Reading…')).toBeNull()
  }, 8000)

  it('updates other rows while one is open and keeps the choice made on the open one', async () => {
    const open = reading(371, 'open.pdf')
    const other = reading(372, 'other.pdf')
    const active: Record<number, ImportJob> = { 371: open, 372: other }
    let listCalls = 0
    const openPreview = preview({
      not_listed: { verified: true, entries: [{ id: 11, date: '2026-03-06', amount: '-100', description: 'Shoe Shop', leave_out: true }] },
    })
    const revised = (leaveOut: number[]) => ({
      ...openPreview,
      version: 'v2',
      not_listed: { verified: true, entries: [{ id: 11, date: '2026-03-06', amount: '-100', description: 'Shoe Shop', leave_out: leaveOut.includes(11) }] },
    })
    const revisedBodies: Array<Record<string, unknown>> = []
    server.use(
      http.get(`${API}/imports`, () => {
        listCalls++
        return HttpResponse.json({ data: [], total: 0, active: [active[371], active[372]], failed: [] })
      }),
      http.get(`${API}/imports/371`, () => {
        const next = { ...job(371, 'open.pdf', { summary: readySummary('2026-01-16') }), preview: openPreview }
        active[371] = next
        return HttpResponse.json({ data: next })
      }),
      http.get(`${API}/imports/372`, () => {
        const next = { ...job(372, 'other.pdf', { summary: readySummary('2026-02-16') }), preview: preview() }
        active[372] = next
        return HttpResponse.json({ data: next })
      }),
      http.post(`${API}/imports/371/commit`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        revisedBodies.push(body)
        return HttpResponse.json({ data: revised((body.leave_out as number[] | undefined) ?? []) })
      }),
    )
    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    fireEvent.click(within(list).getByRole('button', { name: 'open.pdf · Reading…' }))
    const box = await screen.findByRole('checkbox', { name: /Shoe Shop/ })
    expect(box).toBeChecked()
    fireEvent.click(box)
    await waitFor(() => expect(revisedBodies).toHaveLength(1))
    expect(revisedBodies[0]).toMatchObject({ preview: true, leave_out: [] })
    await waitFor(() => expect(screen.getByRole('checkbox', { name: /Shoe Shop/ })).not.toBeChecked())
    await waitFor(() => expect(screen.getByRole('button', { name: 'Import 1 new' })).toBeEnabled())

    // Wait past a list poll for the other row while this one is open.
    await new Promise((resolve) => setTimeout(resolve, 2300))
    expect(screen.getByRole('checkbox', { name: /Shoe Shop/ })).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Import 1 new' })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: 'Back to list' }))
    const back = await screen.findByRole('region', { name: 'Pending statements' })
    expect(within(back).getByRole('button', { name: 'other.pdf · Ready' })).toBeVisible()
    expect(within(back).getByRole('button', { name: 'open.pdf · Ready' })).toBeVisible()
    expect(listCalls).toBeGreaterThanOrEqual(2)
  }, 10000)

  it('names the save button in the singular only for one Ready statement', async () => {
    const rows = [
      job(381, 'a.pdf', { summary: readySummary('2026-01-16') }),
      reading(382, 'b.pdf'),
      reading(383, 'c.pdf'),
    ]
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: rows, failed: [] })))
    const one = renderModal()
    await screen.findByRole('button', { name: 'Import 1 statement' })
    one.unmount()

    const ready = [job(381, 'a.pdf', { summary: readySummary('2026-01-16') }), job(382, 'b.pdf', { summary: readySummary('2026-02-16') }), job(383, 'c.pdf', { summary: readySummary('2026-03-16') })]
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: ready, failed: [] })))
    const many = renderModal()
    await screen.findByRole('button', { name: 'Import 3 statements' })
    many.unmount()

    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: rows.slice(1), failed: [] })))
    renderModal()
    expect(await screen.findByRole('button', { name: 'Import 0 statements' })).toBeDisabled()
  })

  it('stops asking the old account’s rows after the account changes', async () => {
    let oldPolls = 0
    const row = reading(601, 'old.pdf')
    server.use(
      http.get(`${API}/imports`, async ({ request }) => {
        if (new URL(request.url).searchParams.get('account_id') === '1') {
          return HttpResponse.json({ data: [], total: 0, active: [row], failed: [] })
        }
        await delay(2600)
        return HttpResponse.json({ data: [], total: 0, active: [], failed: [] })
      }),
      http.get(`${API}/imports/601`, () => {
        oldPolls++
        return HttpResponse.json({ data: row })
      }),
    )
    const view = render(<AccountImports accountID={1} version={0} onOpen={vi.fn()} />)
    expect(await screen.findByText(/old\.pdf/)).toBeVisible()
    view.rerender(<AccountImports accountID={2} version={0} onOpen={vi.fn()} />)
    expect(screen.queryByText(/old\.pdf/)).toBeNull()
    await new Promise((resolve) => setTimeout(resolve, 2300))
    expect(oldPolls).toBe(0)
  }, 8000)

  it('keeps asking the account page rows after one question fails', async () => {
    let firstPolls = 0
    const rows = [reading(501, 'one.pdf'), reading(502, 'two.pdf')]
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: rows, failed: [] })),
      http.get(`${API}/imports/501`, () => {
        firstPolls++
        if (firstPolls === 1) return HttpResponse.error()
        return HttpResponse.json({ data: job(501, 'one.pdf', { summary: readySummary('2026-01-16') }) })
      }),
      http.get(`${API}/imports/502`, () => HttpResponse.json({ data: job(502, 'two.pdf', { summary: readySummary('2026-02-16') }) })),
      http.get(`${API}/imports/503`, () => HttpResponse.json({ data: job(503, 'three.pdf', { summary: readySummary('2026-03-16') }) })),
    )
    render(<AccountImports accountID={fx.account1.id} version={0} onOpen={vi.fn()} />)
    const list = await screen.findByRole('list', { name: 'Statement imports' })
    expect(list).toHaveTextContent('2 statements to review')
    expect(await within(list).findByText('1 Ready · 1 reading', undefined, { timeout: 4000 })).toBeVisible()
    expect(await within(list).findByText('2 Ready', undefined, { timeout: 4000 })).toBeVisible()
    expect(firstPolls).toBeGreaterThanOrEqual(2)
  }, 10000)
})
