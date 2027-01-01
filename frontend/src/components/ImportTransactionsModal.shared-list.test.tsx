import { useState } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router-dom'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import * as fx from '../test/fixtures'
import { ImportTransactionsModal } from './ImportTransactionsModal'
import { AccountImports } from './accounts/AccountImports'
import type { ImportJob, ImportSummary } from '../types/transaction'

beforeEach(() => { resetStores() })

const API = '/api/v1'

function job(id: number, fileName: string, extra: Partial<ImportJob> = {}): ImportJob {
  return {
    id, account_id: fx.account1.id, status: 'extracted', phase: 'preview', source: 'pdf', file_name: fileName,
    dispatch_state: 'received', rows_total: 3, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:01Z',
    ...extra,
  }
}

const readySummary = (date: string): ImportSummary => ({
  state: 'ready', statement_date: date, period_start: date.slice(0, 8) + '01', period_end: date,
  new_count: 4, closing_balance: '-398500', currency: 'USD',
})

function preview(version = 'v1') {
  return {
    version, committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
    total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
    rows: [{ line: 1, page: 1, date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new' as const, confidence: 0.95, needs_review: false }],
  }
}

const committed = { committed: true, source: 'pdf', total_rows: 4, new_count: 4, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 4, rows: [] }

function renderModal() {
  return render(
    <MemoryRouter>
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} onUndone={vi.fn()} />
    </MemoryRouter>,
  )
}

describe('Import list sharing and updating (#1286)', () => {
  it('shows the known rows at once when coming back, marks updating, and lets rows be clicked while updating', async () => {
    const row = job(201, 'nov.pdf', { summary: readySummary('2026-11-16') })
    let listCalls = 0
    let releaseSecond!: () => void
    const secondGate = new Promise<void>((resolve) => { releaseSecond = resolve })
    server.use(
      http.get(`${API}/imports`, async () => {
        listCalls++
        if (listCalls === 2) await secondGate
        return HttpResponse.json({ data: [], total: 0, active: [row], failed: [] })
      }),
      http.get(`${API}/imports/201`, () => HttpResponse.json({ data: { ...row, preview: preview() } })),
    )
    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    fireEvent.click(within(list).getByRole('button', { name: 'nov.pdf · Ready' }))
    expect(await screen.findByRole('button', { name: 'Import 1 new' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Back to list' }))

    // The row is there before the new list answer arrives, and the list says it is updating.
    const back = await screen.findByRole('region', { name: 'Pending statements' })
    expect(within(back).getByRole('button', { name: 'nov.pdf · Ready' })).toBeVisible()
    expect(within(back).getByText('Updating…')).toBeVisible()
    expect(within(back).getByRole('button', { name: 'nov.pdf · Ready' })).toBeEnabled()
    expect(listCalls).toBe(2)

    releaseSecond()
    await waitFor(() => expect(within(back).queryByText('Updating…')).toBeNull())
  })

  it('drops a late older list answer and keeps a discarded row gone at once', async () => {
    const row = job(202, 'nov.pdf', { summary: readySummary('2026-11-16') })
    let listCalls = 0
    let releaseSecond!: () => void
    const secondGate = new Promise<void>((resolve) => { releaseSecond = resolve })
    server.use(
      http.get(`${API}/imports`, async () => {
        listCalls++
        if (listCalls === 2) {
          await secondGate
          // A stale answer from before the discard.
          return HttpResponse.json({ data: [], total: 0, active: [row], failed: [] })
        }
        if (listCalls >= 3) return HttpResponse.json({ data: [], total: 0, active: [], failed: [] })
        return HttpResponse.json({ data: [], total: 0, active: [row], failed: [] })
      }),
      http.get(`${API}/imports/202`, () => HttpResponse.json({ data: { ...row, preview: preview() } })),
      http.post(`${API}/imports/202/discard`, () => HttpResponse.json({ data: { ...row, status: 'failed', phase: 'discarded', error_code: 'discarded', error_message: 'Preview discarded by the user.' } })),
    )
    renderModal()
    let list = await screen.findByRole('region', { name: 'Pending statements' })
    fireEvent.click(within(list).getByRole('button', { name: 'nov.pdf · Ready' }))
    expect(await screen.findByRole('button', { name: 'Import 1 new' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Back to list' }))
    list = await screen.findByRole('region', { name: 'Pending statements' })
    expect(within(list).getByText('Updating…')).toBeVisible()

    // While the old list answer is still on its way, discard the row from the list.
    fireEvent.click(within(list).getByRole('button', { name: 'nov.pdf · Ready' }))
    expect(await screen.findByRole('button', { name: 'Discard preview' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Discard preview' }))
    expect(await screen.findByText(/No statements are waiting/)).toBeVisible()
    expect(screen.queryByText('nov.pdf')).toBeNull()
    expect(screen.getByText('Updating…')).toBeVisible()

    releaseSecond()
    await waitFor(() => expect(screen.queryByText('Updating…')).toBeNull())
    expect(screen.queryByText('nov.pdf')).toBeNull()
    expect(listCalls).toBe(3)
  })

  it('makes one list request when the page reminder and the import dialog ask together', async () => {
    let listCalls = 0
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    const row = job(203, 'shared.pdf', { summary: readySummary('2026-11-16') })
    server.use(
      http.get(`${API}/imports`, async () => {
        listCalls++
        await gate
        return HttpResponse.json({ data: [], total: 0, active: [row], failed: [] })
      }),
      http.get(`${API}/imports/203`, () => HttpResponse.json({ data: { ...row, preview: preview() } })),
    )
    render(
      <MemoryRouter>
        <AccountImports accountID={fx.account1.id} version={0} onOpen={vi.fn()} />
        <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} onUndone={vi.fn()} />
      </MemoryRouter>,
    )
    await waitFor(() => expect(listCalls).toBe(1))
    release()
    const reminder = await screen.findByRole('list', { name: 'Statement imports' })
    expect(reminder).toHaveTextContent('shared.pdf')
    const dialog = screen.getByRole('region', { name: 'Pending statements' })
    expect(within(dialog).getByRole('button', { name: 'shared.pdf · Ready' })).toBeVisible()
    expect(listCalls).toBe(1)
  })

  it('makes one list request after a save shared by the reminder and the dialog', async () => {
    let listCalls = 0
    let active = [job(204, 'saved.pdf', { summary: readySummary('2026-11-16') })]
    server.use(
      http.get(`${API}/imports`, () => {
        listCalls++
        return HttpResponse.json({ data: [], total: 0, active, failed: [] })
      }),
      http.get(`${API}/imports/204`, () => HttpResponse.json({ data: { ...active[0], preview: preview() } })),
      http.post(`${API}/imports/204/commit`, () => {
        active = []
        return HttpResponse.json({ data: committed })
      }),
    )
    function Page() {
      const [version, setVersion] = useState(0)
      return (
        <MemoryRouter>
          <AccountImports accountID={fx.account1.id} version={version} onOpen={vi.fn()} />
          <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={() => setVersion((v) => v + 1)} onUndone={() => setVersion((v) => v + 1)} />
        </MemoryRouter>
      )
    }
    render(<Page />)
    await screen.findByRole('region', { name: 'Pending statements' })
    await waitFor(() => expect(listCalls).toBe(1))
    fireEvent.click(screen.getByRole('button', { name: 'saved.pdf · Ready' }))
    expect(await screen.findByRole('button', { name: 'Import 1 new' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Import 1 new' }))
    await waitFor(() => expect(listCalls).toBe(2))
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(listCalls).toBe(2)
  })

  it('saves every Ready statement with one list refresh after all of them, not one per file', async () => {
    const rows = [
      job(211, 'nov.pdf', { summary: readySummary('2026-11-16') }),
      job(212, 'oct.pdf', { summary: readySummary('2026-10-16') }),
      job(213, 'sep.pdf', { summary: readySummary('2026-09-16') }),
    ]
    let listCalls = 0
    const callsAtCommit: number[] = []
    const committedIDs: number[] = []
    server.use(
      http.get(`${API}/imports`, () => {
        listCalls++
        return HttpResponse.json({ data: [], total: 0, active: rows, failed: [] })
      }),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: { ...rows.find((r) => r.id === Number(params.id))!, preview: preview(`v-${params.id}`) } })),
      http.post(`${API}/imports/:id/commit`, ({ params }) => {
        callsAtCommit.push(listCalls)
        committedIDs.push(Number(params.id))
        return HttpResponse.json({ data: committed })
      }),
    )
    renderModal()
    await screen.findByRole('button', { name: 'Import 3 statements' })
    expect(listCalls).toBe(1)
    fireEvent.click(screen.getByRole('button', { name: 'Import 3 statements' }))
    await waitFor(() => expect(committedIDs).toEqual([213, 212, 211]))
    expect(await screen.findByText('Imported 3 statements. Nothing left to look at.')).toBeVisible()
    expect(callsAtCommit).toEqual([1, 1, 1])
    await waitFor(() => expect(listCalls).toBe(2))
  })
  it('keeps a dismissed reminder row gone when an older list answer arrives late', async () => {
    const failedRow = job(221, 'bad.pdf', {
      status: 'failed', phase: 'failed', error_code: 'incomplete',
      error_message: 'The statement ended before the total.', rows_total: 0,
    })
    let listCalls = 0
    let releaseSecond!: () => void
    const secondGate = new Promise<void>((resolve) => { releaseSecond = resolve })
    server.use(
      http.get(`${API}/imports`, async () => {
        listCalls++
        if (listCalls === 2) {
          await secondGate
          // The older request answered with the row before it was discarded.
          return HttpResponse.json({ data: [], total: 0, active: [], failed: [failedRow] })
        }
        if (listCalls >= 3) return HttpResponse.json({ data: [], total: 0, active: [], failed: [] })
        return HttpResponse.json({ data: [], total: 0, active: [], failed: [failedRow] })
      }),
      http.post(`${API}/imports/221/discard`, () => HttpResponse.json({
        data: { ...failedRow, phase: 'discarded', error_code: 'discarded', error_message: 'Preview discarded by the user.', discarded_at: '2026-12-30T18:10:00Z' },
      })),
    )
    const view = render(<MemoryRouter><AccountImports accountID={fx.account1.id} version={0} onOpen={vi.fn()} /></MemoryRouter>)
    const reminder = await screen.findByRole('list', { name: 'Statement imports' })
    expect(reminder).toHaveTextContent('bad.pdf')
    view.rerender(<MemoryRouter><AccountImports accountID={fx.account1.id} version={1} onOpen={vi.fn()} /></MemoryRouter>)
    await waitFor(() => expect(listCalls).toBe(2))
    fireEvent.click(within(reminder).getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(screen.queryByText(/bad\.pdf/)).toBeNull())
    releaseSecond()
    await waitFor(() => expect(listCalls).toBe(3))
    await waitFor(() => expect(screen.queryByText(/bad\.pdf/)).toBeNull())
  })

})
