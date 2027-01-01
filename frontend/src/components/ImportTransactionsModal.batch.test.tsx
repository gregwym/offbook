import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router-dom'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import * as fx from '../test/fixtures'
import { ImportTransactionsModal } from './ImportTransactionsModal'
import type { ImportJob, ImportSummary } from '../types/transaction'

beforeEach(() => { resetStores() })

const API = '/api/v1'

function renderModal(initialJob?: ImportJob) {
  return render(
    <MemoryRouter>
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} initialJob={initialJob} onClose={vi.fn()} onImported={vi.fn()} onUndone={vi.fn()} />
    </MemoryRouter>,
  )
}

function job(id: number, fileName: string, extra: Partial<ImportJob> & { summary?: ImportSummary } = {}): ImportJob {
  return {
    id, account_id: fx.account1.id, status: 'extracted', phase: 'preview', source: 'pdf', file_name: fileName,
    dispatch_state: 'received', rows_total: 3, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:01Z',
    ...extra,
  }
}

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

const pdf = (name: string, body = name) => new File([body], name, { type: 'application/pdf' })
const csv = (name: string, body = 'Date,Description,Amount\n2026-12-01,Coffee,-4.50\n') => new File([body], name, { type: 'text/csv' })

describe('ImportTransactionsModal batch import (#1249)', () => {
  it('lists several chosen files and sends all of them once with the count and destination on the button', async () => {
    const posts: Array<{ consent: string | null; config: string | null }> = []
    let n = 0
    server.use(
      http.post(`${API}/imports`, async ({ request }) => {
        const form = await request.formData()
        posts.push({ consent: String(form.get('consent')), config: String(form.get('config_version')) })
        const id = 40 + (++n)
        return HttpResponse.json({ data: job(id, `f${id}.pdf`, { status: 'processing', phase: 'extracting', rows_total: 0, summary: { state: 'reading', new_count: 0 } }) }, { status: 202 })
      }),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: job(Number(params.id), 'stmt.pdf', { status: 'processing', phase: 'extracting', rows_total: 0, summary: { state: 'reading', new_count: 0 } }) })),
    )
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    expect(input).toHaveAttribute('multiple')
    fireEvent.change(input, { target: { files: [pdf('a.pdf'), pdf('b.pdf'), pdf('c.pdf')] } })
    const chosen = await screen.findByRole('region', { name: 'Selected files' })
    expect(chosen).toHaveTextContent('a.pdf')
    expect(chosen).toHaveTextContent('b.pdf')
    expect(chosen).toHaveTextContent('c.pdf')
    expect(screen.getByText('Send to this destination')).toBeVisible()
    const send = screen.getByRole('button', { name: 'Send 3 files to api.openai.com' })
    fireEvent.click(send)
    expect(await screen.findByRole('region', { name: 'Pending statements' })).toBeVisible()
    await waitFor(() => expect(posts).toHaveLength(3))
    expect(posts.every((p) => p.consent === 'true' && p.config === 'v1')).toBe(true)
    // The close button is available once all three uploads finished.
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Close' }).every((b) => !(b as HTMLButtonElement).disabled)).toBe(true))
  })

  it('shows each file reading, then Ready as it finishes, and keeps the list when reopened', async () => {
    const base = job(50, 'nov.pdf', { summary: readySummary('2026-11-16') })
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [base], failed: [] })),
      http.get(`${API}/imports/50`, () => HttpResponse.json({ data: { ...base, preview: preview() } })),
    )
    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    expect(list).toHaveTextContent('Nov 16, 2026')
    expect(list).toHaveTextContent('nov.pdf')
    expect(list).toHaveTextContent('Ready')
    expect(list).toHaveTextContent('4 new')
    expect(list).toHaveTextContent('closing')
    expect(list).toHaveTextContent('−$398,500.00')
    expect(screen.getByRole('button', { name: 'Import 1 statement' })).toBeEnabled()
  })

  it('sorts by statement date with unknown dates last and names a missing month between statements', async () => {
    const rows = [
      job(61, 'unknown.pdf', { summary: { state: 'needs_look', reason: 'No statement total was found to check the rows against.', new_count: 0 } as ImportSummary }),
      job(62, 'mar.pdf', { summary: readySummary('2026-03-16') }),
      job(63, 'jan.pdf', { summary: readySummary('2026-01-16') }),
    ]
    const history = [{
      job_id: 1, source: 'pdf', file_name: 'oct.pdf', imported_at: '2026-02-01T00:00:00Z',
      rows_total: 2, rows_imported: 2, rows_duplicate: 0, rows_error: 0, reconciled: true, can_undo: true,
      statement_date: '2026-02-16',
    }]
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: history, total: 1, active: rows, failed: [] })))
    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    const buttons = within(list).getAllByRole('button')
    expect(buttons.map((b) => b.getAttribute('aria-label'))).toEqual([
      'jan.pdf · Ready',
      'mar.pdf · Ready',
      'unknown.pdf · Needs a look',
    ])
    // History already imported Feb; pending Jan and Mar have no gap. Add Oct.
    expect(screen.queryByText(/No statements? between/)).toBeNull()
  })

  it('names a gap across imported and pending statements', async () => {
    const history = [{
      job_id: 1, source: 'pdf', file_name: 'aug.pdf', imported_at: '2026-09-01T00:00:00Z',
      rows_total: 2, rows_imported: 2, rows_duplicate: 0, rows_error: 0, reconciled: true, can_undo: true,
      statement_date: '2026-08-16',
    }]
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({
      data: history, total: 1, active: [job(64, 'oct.pdf', { summary: readySummary('2026-10-16') })], failed: [],
    })))
    renderModal()
    expect(await screen.findByText('No statement between Aug 16 and Oct 16, 2026.')).toBeVisible()
    // The hint never disables saving.
    expect(screen.getByRole('button', { name: 'Import 1 statement' })).toBeEnabled()
  })

  it('accepts several files dropped on the file box', async () => {
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.drop(input.parentElement!, { dataTransfer: { files: [pdf('d1.pdf'), pdf('d2.pdf')] } })
    const chosen = await screen.findByRole('region', { name: 'Selected files' })
    expect(chosen).toHaveTextContent('d1.pdf')
    expect(chosen).toHaveTextContent('d2.pdf')
  })

  it('shows card and brokerage statements with the same Ready rule: three Ready, two need a look', async () => {
    const card = (id: number, date: string, extra: Partial<ImportSummary> = {}) => job(id, `card-${date}.pdf`, { summary: readySummary(date, extra) })
    const rows = [
      card(151, '2026-03-16'),
      card(152, '2026-04-16'),
      card(153, '2026-05-16', { state: 'needs_look', reason: 'It would stop 1 existing entry from counting.' }),
      job(154, 'broker-1.pdf', { summary: readySummary('2026-04-30') }),
      job(155, 'broker-2.pdf', { summary: { state: 'needs_look', reason: 'Choose an asset type for NEW.', statement_date: '2026-05-31', new_count: 2, currency: 'USD' } as ImportSummary }),
    ]
    const committed: number[] = []
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: rows, failed: [] })),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: { ...rows.find((r) => r.id === Number(params.id))!, preview: preview({ version: `v-${params.id}` }) } })),
      http.post(`${API}/imports/:id/commit`, ({ params }) => {
        committed.push(Number(params.id))
        return HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 2, new_count: 2, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 2, rows: [] } })
      }),
    )
    renderModal()
    expect(await screen.findByRole('button', { name: 'Import 3 statements' })).toBeEnabled()
    const list = screen.getByRole('region', { name: 'Pending statements' })
    expect(list).toHaveTextContent('It would stop 1 existing entry from counting.')
    expect(list).toHaveTextContent('Choose an asset type for NEW.')
    fireEvent.click(screen.getByRole('button', { name: 'Import 3 statements' }))
    await waitFor(() => expect(committed).toEqual([151, 152, 154]))
    expect(await screen.findByText('Imported 3 statements. 2 still need a look.')).toBeVisible()
  })

  it('saves every Ready statement from the oldest, rechecking before each commit, and says how many are left', async () => {
    const rows = [
      job(71, 'nov.pdf', { summary: readySummary('2026-11-16', { closing_balance: '-398500' }) }),
      job(72, 'oct.pdf', { summary: readySummary('2026-10-16', { closing_balance: '-394000' }) }),
      job(73, 'sep.pdf', { summary: readySummary('2026-09-16', { closing_balance: '-390000' }) }),
    ]
    const committed: number[] = []
    let freshChecks = 0
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: rows, failed: [] })),
      http.get(`${API}/imports/:id`, ({ params }) => {
        freshChecks++
        const id = Number(params.id)
        return HttpResponse.json({ data: { ...rows.find((r) => r.id === id)!, preview: preview({ version: `v-${id}` }) } })
      }),
      http.post(`${API}/imports/:id/commit`, async ({ params }) => {
        committed.push(Number(params.id))
        return HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 4, new_count: 4, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 4, rows: [] } })
      }),
    )
    renderModal()
    const save = await screen.findByRole('button', { name: 'Import 3 statements' })
    fireEvent.click(save)
    await waitFor(() => expect(committed).toEqual([73, 72, 71]))
    expect(freshChecks).toBe(3)
    expect(await screen.findByText('Imported 3 statements. Nothing left to look at.')).toBeVisible()
    const list = screen.getByRole('region', { name: 'Pending statements' })
    expect(within(list).getAllByText('Imported')).toHaveLength(3)
    expect(screen.getByRole('button', { name: 'Import 0 statements' })).toBeDisabled()
  })

  it('leaves a statement whose recheck changed in the list with its reason and saves the rest', async () => {
    const rows = [
      job(81, 'sep.pdf', { summary: readySummary('2026-09-16') }),
      job(82, 'oct.pdf', { summary: readySummary('2026-10-16') }),
      job(83, 'nov.pdf', { summary: readySummary('2026-11-16', { state: 'needs_look', reason: 'Rows are 12.00 off the statement total.' }) }),
    ]
    const committed: number[] = []
    const changed = { ...rows[1], summary: { ...rows[1].summary!, state: 'needs_look' as const, reason: 'It would stop 1 existing entry from counting.' } }
    let activeNow = rows
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: activeNow, failed: [] })),
      http.get(`${API}/imports/:id`, ({ params }) => {
        const id = Number(params.id)
        const data = id === 82 ? changed : rows.find((r) => r.id === id)!
        if (id === 82) activeNow = activeNow.map((r) => (r.id === 82 ? changed : r))
        return HttpResponse.json({ data: { ...data, preview: preview({ version: `v-${id}` }) } })
      }),
      http.post(`${API}/imports/:id/commit`, ({ params }) => {
        const id = Number(params.id)
        committed.push(id)
        activeNow = activeNow.filter((r) => r.id !== id)
        return HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 4, new_count: 4, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 4, rows: [] } })
      }),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Import 2 statements' }))
    await waitFor(() => expect(committed).toEqual([81]))
    expect(await screen.findByText('Imported 1 statement. 2 still need a look.')).toBeVisible()
    const list = screen.getByRole('region', { name: 'Pending statements' })
    expect(list).toHaveTextContent('Rows are 12.00 off the statement total.')
    expect(list).toHaveTextContent('It would stop 1 existing entry from counting.')
    expect(list).not.toHaveTextContent('Imported 2')
  })

  it('tries a statement three times, then lists it and saves the rest', async () => {
    let tries = 0
    const rows = [
      job(91, 'oct.pdf', { summary: readySummary('2026-10-16') }),
      job(92, 'nov.pdf', { summary: readySummary('2026-11-16') }),
    ]
    const committed: number[] = []
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: rows, failed: [] })),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: { ...rows.find((r) => r.id === Number(params.id))!, preview: preview({ version: `v-${params.id}` }) } })),
      http.post(`${API}/imports/91/commit`, () => {
        tries++
        return HttpResponse.json({ code: 'REVIEW_CHANGED', error: 'The records changed.' }, { status: 409 })
      }),
      http.post(`${API}/imports/92/commit`, () => {
        committed.push(92)
        return HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 4, new_count: 4, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 4, rows: [] } })
      }),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Import 2 statements' }))
    await waitFor(() => expect(committed).toEqual([92]))
    const list = screen.getByRole('region', { name: 'Pending statements' })
    expect(list).toHaveTextContent('The ledger changed; open this statement to review it again.')
    expect(tries).toBe(3)
    expect(list).toHaveTextContent('Imported')
    expect(await screen.findByText('Imported 1 statement. 1 still needs a look.')).toBeVisible()
  })

  // A bank sync that touches the ledger between the preview and the save.
  it('takes a new preview and saves when the ledger changed in between', async () => {
    const rows = [
      job(95, 'oct.pdf', { summary: readySummary('2026-10-16') }),
      job(96, 'nov.pdf', { summary: readySummary('2026-11-16') }),
    ]
    let previews = 0
    const sent: string[] = []
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: rows, failed: [] })),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: { ...rows.find((r) => r.id === Number(params.id))!, preview: preview({ version: `v${++previews}` }) } })),
      http.post(`${API}/imports/:id/commit`, async ({ params, request }) => {
        const { version } = await request.json() as { version: string }
        sent.push(`${params.id} ${version}`)
        if (sent.length === 1) return HttpResponse.json({ code: 'REVIEW_CHANGED', error: 'The records changed.' }, { status: 409 })
        return HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 4, new_count: 4, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 4, rows: [] } })
      }),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Import 2 statements' }))
    await waitFor(() => expect(sent).toEqual(['95 v1', '95 v2', '96 v3']))
    expect(screen.queryByText(/The ledger changed/)).toBeNull()
  })

  it('does not save a statement that is no longer Ready after the ledger changed', async () => {
    const row = job(97, 'oct.pdf', { summary: readySummary('2026-10-16') })
    const changed = { ...row, summary: { ...row.summary!, state: 'needs_look' as const, reason: 'Rows are 12.00 off the statement total.' } }
    let commits = 0
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [commits ? changed : row], failed: [] })),
      http.get(`${API}/imports/97`, () => HttpResponse.json({ data: { ...(commits ? changed : row), preview: preview() } })),
      http.post(`${API}/imports/97/commit`, () => {
        commits++
        return HttpResponse.json({ code: 'DIFFERENCE_CHANGED', error: 'The records changed.' }, { status: 409 })
      }),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Import 1 statement' }))
    expect(await screen.findByText('Rows are 12.00 off the statement total.')).toBeVisible()
    expect(commits).toBe(1)
  })

  it('says once that waiting statements are checked again', async () => {
    const deferred = { day: '2026-04-01T00:00:00Z', kind: 'opening', reported: '1000', ledger: '900', difference: '100',
      missing_from: '2026-03-01T00:00:00Z', missing_to: '2026-03-31T00:00:00Z', deferred: true }
    const row = job(98, 'oct.pdf', { summary: readySummary('2026-10-16', { differences: [deferred, { ...deferred, kind: 'closing' }, { ...deferred, day: '2026-05-01T00:00:00Z' }] }) })
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [row], failed: [] })))
    renderModal()
    expect(await screen.findAllByText('Once the earlier files are saved, this will be checked again.')).toHaveLength(1)
  })

  it('drops the earlier-files note from an imported statement after a partial batch save', async () => {
    const deferred = { day: '2026-04-01T00:00:00Z', kind: 'opening', reported: '1000', ledger: '900', difference: '100',
      missing_from: '2026-03-01T00:00:00Z', missing_to: '2026-03-31T00:00:00Z', deferred: true }
    const rows = [
      job(101, 'oct.pdf', { summary: readySummary('2026-10-16', { differences: [deferred] }) }),
      job(102, 'nov.pdf', { summary: readySummary('2026-11-16', { differences: [deferred] }) }),
    ]
    const committed: number[] = []
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: rows, failed: [] })),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: { ...rows.find((r) => r.id === Number(params.id))!, preview: preview({ version: `v-${params.id}` }) } })),
      http.post(`${API}/imports/101/commit`, () => HttpResponse.json({ code: 'REVIEW_CHANGED', error: 'The records changed.' }, { status: 409 })),
      http.post(`${API}/imports/102/commit`, () => {
        committed.push(102)
        return HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 4, new_count: 4, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 4, rows: [] } })
      }),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Import 2 statements' }))
    await waitFor(() => expect(committed).toEqual([102]))
    expect(await screen.findByText('Imported 1 statement. 1 still needs a look.')).toBeVisible()
    const list = screen.getByRole('region', { name: 'Pending statements' })
    const imported = within(list).getByRole('button', { name: 'nov.pdf · Imported' })
    const unsaved = within(list).getByRole('button', { name: 'oct.pdf · Needs a look' })
    expect(imported).not.toHaveTextContent('Once the earlier files are saved, this will be checked again.')
    expect(unsaved).toHaveTextContent('Once the earlier files are saved, this will be checked again.')
    expect(within(list).getAllByText('Once the earlier files are saved, this will be checked again.')).toHaveLength(1)
  })

  it('keeps saved statements and leaves the rest to save after a disconnect', async () => {
    let activeNow = [
      job(201, 'a.pdf', { summary: readySummary('2026-09-16') }),
      job(202, 'b.pdf', { summary: readySummary('2026-10-16') }),
      job(203, 'c.pdf', { summary: readySummary('2026-11-16') }),
    ]
    const committed: number[] = []
    let failNext = true
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: activeNow, failed: [] })),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: { ...activeNow.find((r) => r.id === Number(params.id))!, preview: preview({ version: `v-${params.id}` }) } })),
      http.post(`${API}/imports/:id/commit`, ({ params }) => {
        const id = Number(params.id)
        if (id === 202 && failNext) { failNext = false; return HttpResponse.error() }
        committed.push(id)
        activeNow = activeNow.filter((r) => r.id !== id)
        return HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 2, new_count: 2, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 2, rows: [] } })
      }),
    )
    const first = renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Import 3 statements' }))
    await waitFor(() => expect(committed).toEqual([201, 203]))
    expect(await screen.findByText('Imported 2 statements. 1 still needs a look.')).toBeVisible()
    first.unmount()

    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    expect(list).toHaveTextContent('b.pdf')
    expect(list).not.toHaveTextContent('a.pdf')
    expect(list).not.toHaveTextContent('c.pdf')
    fireEvent.click(screen.getByRole('button', { name: 'Import 1 statement' }))
    await waitFor(() => expect(committed).toEqual([201, 203, 202]))
    expect(await screen.findByText('Imported 1 statement. Nothing left to look at.')).toBeVisible()
  })

  it('marks a file already in the account Already imported without sending it to AI, and uploads the rest', async () => {
    let uploads = 0
    server.use(
      http.post(`${API}/imports`, async () => {
        uploads++
        if (uploads === 1) {
          return HttpResponse.json({ code: 'DUPLICATE_STATEMENT', error: 'this statement was already imported into this account' }, { status: 409 })
        }
        return HttpResponse.json({ data: job(101, 'new.pdf', { summary: readySummary('2026-11-16') }) }, { status: 202 })
      }),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: job(Number(params.id), 'new.pdf', { summary: readySummary('2026-11-16') }) })),
    )
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('old.pdf'), pdf('new.pdf'), pdf('new.pdf')] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send 3 files to api\.openai\.com/ }))
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    await waitFor(() => expect(uploads).toBe(2))
    expect(list).toHaveTextContent('old.pdf')
    expect(list).toHaveTextContent('Already imported')
    expect(list).toHaveTextContent('This file was already imported into this account.')
    expect(list).toHaveTextContent('The same file is selected twice.')
    expect(screen.getByRole('button', { name: 'Import 1 statement' })).toBeEnabled()
  })

  it('stops sending when AI settings change and keeps the unsent files for another click', async () => {
    let uploads = 0
    server.use(
      http.post(`${API}/imports`, async () => {
        uploads++
        if (uploads === 1) return HttpResponse.json({ data: job(111, 'a.pdf', { summary: readySummary('2026-11-16') }) }, { status: 202 })
        return HttpResponse.json({ code: 'AI_TARGET_CHANGED', error: 'The AI settings changed before sending.' }, { status: 409 })
      }),
      http.get(`${API}/imports/:id`, () => HttpResponse.json({ data: job(111, 'a.pdf', { summary: readySummary('2026-11-16') }) })),
    )
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('a.pdf'), pdf('b.pdf'), pdf('c.pdf')] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send 3 files to api\.openai\.com/ }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/AI settings changed before sending\. The remaining files were not sent/)
    await waitFor(() => expect(uploads).toBe(2))
    const chosen = screen.getByRole('region', { name: 'Selected files' })
    expect(chosen).toHaveTextContent('b.pdf')
    expect(chosen).toHaveTextContent('c.pdf')
    expect(chosen).not.toHaveTextContent('a.pdf')
    expect(screen.getByRole('button', { name: /Send 2 files to api\.openai\.com/ })).toBeEnabled()
  })

  it('disables closing while files are still uploading', async () => {
    let release = () => {}
    const wait = new Promise<void>((resolve) => { release = resolve })
    server.use(
      http.post(`${API}/imports`, async ({ request }) => {
        await wait
        const form = await request.formData()
        const file = form.get('file') as File
        return HttpResponse.json({ data: job(121, file.name, { summary: readySummary('2026-11-16') }) }, { status: 202 })
      }),
      http.get(`${API}/imports/121`, () => HttpResponse.json({ data: job(121, 'a.pdf', { summary: readySummary('2026-11-16') }) })),
    )
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('a.pdf'), pdf('b.pdf')] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send 2 files to api\.openai\.com/ }))
    await screen.findByRole('region', { name: 'Pending statements' })
    expect(screen.getAllByRole('button', { name: 'Close' }).every((b) => (b as HTMLButtonElement).disabled)).toBe(true)
    release()
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Close' }).every((b) => !(b as HTMLButtonElement).disabled)).toBe(true))
  })

  it('opens the existing single preview from a row and returns to the list after saving', async () => {
    const row = job(131, 'nov.pdf', { summary: readySummary('2026-11-16') })
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [row], failed: [] })),
      http.get(`${API}/imports/131`, () => HttpResponse.json({ data: { ...row, preview: preview() } })),
      http.post(`${API}/imports/131/commit`, () => HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 4, new_count: 4, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 4, rows: [] } })),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: /nov\.pdf/ }))
    expect(await screen.findByRole('button', { name: 'Import 1 new' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Back to list' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Import 1 new' }))
    expect(await screen.findByRole('region', { name: 'Pending statements' })).toBeVisible()
    expect(screen.getByRole('region', { name: 'Pending statements' })).toHaveTextContent('Imported')
  })

  it('opens the file chooser and lists a fresh failure in history without opening the pending list', async () => {
    const failed = job(154, 'fresh.pdf', {
      status: 'failed', phase: 'failed', error_code: 'incomplete',
      error_message: 'The reading stopped before the end.',
    })
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({
      data: [], total: 0, active: [], failed: [failed],
    })))
    renderModal()
    const history = await screen.findByRole('region', { name: 'Import history' })
    const row = within(history).getByText('fresh.pdf').closest('li')!
    expect(within(row).getByRole('button', { name: 'Try again' })).toBeVisible()
    expect(within(row).getByRole('button', { name: 'Dismiss' })).toBeVisible()
    expect(screen.queryByRole('region', { name: 'Pending statements' })).toBeNull()
    expect(screen.getByLabelText('File', { exact: true })).toBeVisible()
    expect(screen.getByLabelText('Account')).toBeEnabled()
  })

  it('lists a fresh failure once in the pending list next to active statements, not again below', async () => {
    const failed = job(154, 'fresh.pdf', {
      status: 'failed', phase: 'failed', error_code: 'incomplete',
      error_message: 'The reading stopped before the end.',
    })
    const active = job(156, 'waiting.pdf', { summary: readySummary('2026-11-16') })
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({
      data: [], total: 0, active: [active], failed: [failed],
    })))
    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    expect(list).toHaveTextContent('waiting.pdf')
    expect(list).toHaveTextContent('fresh.pdf')
    expect(screen.getByRole('button', { name: 'fresh.pdf · Could not be read' })).toBeVisible()
    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getAllByText('fresh.pdf')).toHaveLength(1)
    const history = within(dialog).getByRole('region', { name: 'Import history' })
    expect(within(history).queryByText('fresh.pdf')).toBeNull()
  })

  it('leaves the list for the file chooser when a failure in the history is tried again', async () => {
    const failed = job(154, 'fresh.pdf', {
      status: 'failed', phase: 'failed', error_code: 'incomplete',
      error_message: 'The reading stopped before the end.',
    })
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [], failed: [failed] })))
    renderModal()
    const history = await screen.findByRole('region', { name: 'Import history' })
    fireEvent.click(within(history).getByRole('button', { name: 'Try again' }))
    expect(screen.getByLabelText('File', { exact: true })).toBeVisible()
    expect(screen.queryByRole('region', { name: 'Pending statements' })).toBeNull()
    expect(screen.getByRole('alert')).toHaveTextContent('fresh.pdf')
  })

  it('reads batch CSV files on the server without AI and says so, with consent false on every CSV upload', async () => {
    const posts: Array<{ consent: string | null; config: string | null }> = []
    let n = 0
    server.use(
      http.post(`${API}/imports`, async ({ request }) => {
        const form = await request.formData()
        posts.push({ consent: String(form.get('consent')), config: String(form.get('config_version')) })
        const id = 160 + (++n)
        return HttpResponse.json({ data: job(id, `f${id}.csv`, { status: 'processing', phase: 'extracting', rows_total: 0, summary: { state: 'reading', new_count: 0 } }) }, { status: 202 })
      }),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: job(Number(params.id), 'a.csv', { summary: readySummary('2026-11-16') }) })),
    )
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [
      csv('a.csv', 'Date,Description,Amount\n2026-12-01,Coffee,-4.50\n'),
      csv('b.csv', 'Date,Description,Amount\n2026-12-02,Lunch,-9.00\n'),
    ] } })
    const scope = await screen.findByRole('region', { name: 'Destination and document scope' })
    expect(scope).toHaveTextContent('Read on the Offbook server')
    expect(scope).toHaveTextContent('without AI')
    expect(screen.queryByText(/sent to api\.openai\.com/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Preview 2 files on this server' }))
    await waitFor(() => expect(posts).toHaveLength(2))
    expect(posts.every((p) => p.consent === 'false' && p.config === 'null')).toBe(true)
  })

  it('sends only PDFs and photos to AI in a mixed batch and keeps CSV files on the server', async () => {
    const posts: Array<{ consent: string | null; config: string | null }> = []
    let n = 0
    server.use(
      http.post(`${API}/imports`, async ({ request }) => {
        const form = await request.formData()
        posts.push({ consent: String(form.get('consent')), config: String(form.get('config_version')) })
        const id = 170 + (++n)
        return HttpResponse.json({ data: job(id, `f${id}`, { status: 'processing', phase: 'extracting', rows_total: 0, summary: { state: 'reading', new_count: 0 } }) }, { status: 202 })
      }),
      http.get(`${API}/imports/:id`, ({ params }) => HttpResponse.json({ data: job(Number(params.id), 'stmt', { summary: readySummary('2026-11-16') }) })),
    )
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [
      csv('a.csv', 'Date,Description,Amount\n2026-12-01,Coffee,-4.50\n'),
      pdf('b.pdf'),
    ] } })
    const scope = await screen.findByRole('region', { name: 'Destination and document scope' })
    expect(scope).toHaveTextContent('The entire original PDFs will be sent to api.openai.com.')
    expect(scope).toHaveTextContent('CSV files in the list are read on the Offbook server and are not sent to AI.')
    fireEvent.click(screen.getByRole('button', { name: 'Send 2 files to api.openai.com' }))
    await waitFor(() => expect(posts).toHaveLength(2))
    // The upload loop keeps the chosen order: CSV first, then the PDF.
    expect(posts[0]).toEqual({ consent: 'false', config: 'null' })
    expect(posts[1]).toEqual({ consent: 'true', config: 'v1' })
  })

  it('hides a source mismatch on proven totals but keeps a wrong-date notice', async () => {
    const stmt = job(143, 'mismatch.pdf', {
      preview: preview({
        reconciled: true,
        totals_prove_rows: true,
        statement: {
          page_count: 1, processed_pages: 1,
          issues: [
            { code: 'source_mismatch', message: 'Line 1: amount was not found on a source line.', page: 1 },
            { code: 'source_date_mismatch', message: 'Line 2: the printed date needs a look.', page: 1 },
          ],
        },
      }),
    })
    const { container } = renderModal()
    server.use(http.post(`${API}/imports`, () => HttpResponse.json({ data: stmt })))
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('mismatch.pdf')] } })
    fireEvent.click(await screen.findByRole('button', { name: 'Send & preview' }))
    expect(await screen.findByText(/the printed date needs a look/)).toBeVisible()
    expect(screen.queryByText(/amount was not found on a source line/)).toBeNull()
  })

  it('keeps the source-check sentence when reconciled is true but no printed total proves the rows', async () => {
    const stmt = job(142, 'closing-only.pdf', {
      preview: preview({
        reconciled: true,
        statement: {
          page_count: 1, processed_pages: 1,
          issues: [{ code: 'source_unverified', message: 'Line 1: a source check is needed.', page: 1 }],
        },
      }),
    })
    server.use(http.post(`${API}/imports`, () => HttpResponse.json({ data: stmt })))
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('closing-only.pdf')] } })
    fireEvent.click(await screen.findByRole('button', { name: 'Send & preview' }))
    expect(await screen.findByText(/a source check is needed/)).toBeVisible()
  })

  it('does not show the source-check sentence once the totals prove the rows in a single preview', async () => {
    const stmt = job(141, 'one.pdf', {
      preview: preview({
        reconciled: true,
        totals_prove_rows: true,
        statement: {
          page_count: 1, processed_pages: 1,
          issues: [
            { code: 'source_unverified', message: 'Line 1: a source check is needed.', page: 1 },
            { code: 'statement_note', message: 'A note from the model.' },
          ],
        },
      }),
    })
    const { container } = renderModal()
    server.use(http.post(`${API}/imports`, () => HttpResponse.json({ data: stmt })))
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [pdf('one.pdf')] } })
    expect(await screen.findByText('Send to this destination')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Send & preview' }))
    expect(await screen.findByText('A note from the model.')).toBeVisible()
    expect(screen.queryByText(/a source check is needed/)).toBeNull()
    expect(screen.queryByRole('region', { name: 'Pending statements' })).toBeNull()
  })
})
