import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router-dom'
import { csvImports, type Step } from '../test/csvImports'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import * as fx from '../test/fixtures'
import { ImportTransactionsModal } from './ImportTransactionsModal'
import type { ImportJob } from '../types/transaction'
import { hashFileHex } from './import/importFile'

beforeEach(() => { resetStores() })

const API = '/api/v1'

function renderModal() {
  return render(
    <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} />,
  )
}

function aiJob(preview: Record<string, unknown>, id = 9) {
  return {
    id, account_id: fx.account1.id, status: 'extracted', phase: 'preview', source: 'pdf',
    file_name: 'stmt.pdf', dispatch_state: 'received', rows_total: preview.total_rows ?? 0,
    preview, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:01Z',
  }
}

describe('ImportTransactionsModal file field accessibility', () => {
  it('names the file control only File and links the hint as its description', async () => {
    renderModal()
    const input = await screen.findByLabelText('File', { selector: 'input[type="file"]' })
    expect(input).toHaveAccessibleName('File')
    expect(input).toHaveAccessibleDescription('A CSV can list transactions or holdings and is read on the Offbook server. PDF and photos leave this app only after your explicit click below.')
    expect(screen.queryByLabelText(/A CSV can list/)).not.toBeInTheDocument()
  })
})

describe('ImportTransactionsModal import history (#376)', () => {
  it('shows empty state when the account has no imports', async () => {
    renderModal()
    expect(await screen.findByText('No completed imports into this account yet.')).toBeInTheDocument()
  })

  it('lists past imports and calls out a statement-total mismatch', async () => {
    server.use(
      http.get(`${API}/imports`, () =>
        HttpResponse.json({
          total: 2,
          data: [
            {
              job_id: 2, source: 'pdf', file_name: 'june.pdf', imported_at: '2026-07-01T00:00:00Z',
              rows_total: 10, rows_imported: 9, rows_duplicate: 1, rows_error: 0,
              reconciled: false, difference: '4.5', doc_totals: ['100'], row_sum: '95.5',
            },
            {
              job_id: 1, source: 'csv', file_name: 'may.csv', imported_at: '2026-06-01T00:00:00Z',
              rows_total: 5, rows_imported: 5, rows_duplicate: 0, rows_error: 0, reconciled: null,
            },
          ],
        }),
      ),
    )
    renderModal()
    expect(await screen.findByText('june.pdf')).toBeInTheDocument()
    expect(screen.getByText('may.csv')).toBeInTheDocument()
    expect(screen.getByText(/Didn’t match statement total/)).toBeInTheDocument()
    expect(screen.getByText(/9 imported · 1 duplicate/)).toBeInTheDocument()
  })

  it('says a holdings file reported balances instead of counting no transactions', async () => {
    const entry = {
      job_id: 4, source: 'csv', file_name: 'positions.csv', imported_at: '2026-07-01T15:00:00Z',
      rows_total: 0, rows_imported: 0, rows_duplicate: 0, rows_error: 0, reconciled: null, can_undo: true,
    }
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ total: 1, data: [entry] })))
    render(
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    expect(await screen.findByText('Reported balances, no transactions')).toBeInTheDocument()
    expect(screen.queryByText(/0 imported/)).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Undo import' }))
    expect(screen.getByText('Remove the balances this file reported?')).toBeInTheDocument()
  })

  it('explains why a pre-undo import has no Undo button', async () => {
    const entry = {
      job_id: 1, source: 'csv', file_name: 'old.csv', imported_at: '2026-07-01T00:00:00Z',
      rows_total: 4, rows_imported: 4, rows_duplicate: 0, rows_error: 0, reconciled: null, can_undo: false,
    }
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ total: 1, data: [entry] })))
    render(
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    expect(await screen.findByText(/Imported before undo was available/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Undo import' })).not.toBeInTheDocument()
  })

  it('undoes an import after an inline confirmation and notifies the caller', async () => {
    const entry = {
      job_id: 3, source: 'csv', file_name: 'july.csv', imported_at: '2026-08-01T00:00:00Z',
      rows_total: 4, rows_imported: 4, rows_duplicate: 0, rows_error: 0, reconciled: null, can_undo: true,
    }
    Object.assign(entry, { preview_available: true })
    const undone = vi.fn()
    const after = { ...entry, can_undo: false, undone_at: '2026-08-02T00:00:00Z', rows_undone: 4 }
    let current = entry
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ total: 1, data: [current] })),
      http.post(`${API}/imports/3/undo`, async ({ request }) => {
        const review = await request.json() as { preview?: boolean; version?: string }
        if (review.preview) return HttpResponse.json({ data: { ...entry, version: 'checked', rows_undone: 4, preserved: 1, balance: { before: '900', after: '1000' } } })
        expect(review.version).toBe('checked')
        current = after
        return HttpResponse.json({ data: after })
      }),
    )
    render(
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} onUndone={undone} />,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Undo import' }))
    expect(await screen.findByText(/evidence and 4 transactions/)).toHaveTextContent('1 edited or otherwise supported entries will stay')
    expect(screen.getByText(/The account balance goes from/)).toHaveTextContent('from $900.00 to $1,000.00')
    fireEvent.click(screen.getByRole('button', { name: 'Yes, undo import' }))
    expect(await screen.findByText(/4 transactions removed/)).toBeInTheDocument()
    expect(undone).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('button', { name: 'Undo import' })).not.toBeInTheDocument()
  })

  it('keeps the entry and shows the error when undo fails', async () => {
    const entry = {
      job_id: 3, source: 'csv', file_name: 'july.csv', imported_at: '2026-08-01T00:00:00Z',
      rows_total: 4, rows_imported: 4, rows_duplicate: 0, rows_error: 0, reconciled: null, can_undo: true,
    }
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ total: 1, data: [entry] })),
      http.post(`${API}/imports/3/undo`, () =>
        HttpResponse.json({ error: 'database is unavailable', code: 'INTERNAL' }, { status: 500 }),
      ),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Undo import' }))
    fireEvent.click(screen.getByRole('button', { name: 'Yes, undo import' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(/database is unavailable/)
    expect(screen.getByRole('button', { name: 'Yes, undo import' })).toBeEnabled()
  })

  it('refreshes the history when a newer import refused the undo, and names it (#637)', async () => {
    const older = {
      job_id: 3, source: 'csv', file_name: 'july.csv', imported_at: '2026-08-01T00:00:00Z',
      rows_total: 4, rows_imported: 4, rows_duplicate: 0, rows_error: 0, reconciled: null, can_undo: true,
    }
    const newer = {
      job_id: 4, source: 'pdf', file_name: 'august.pdf', imported_at: '2026-09-01T00:00:00Z',
      rows_total: 1, rows_imported: 1, rows_duplicate: 0, rows_error: 0, reconciled: null, can_undo: true,
    }
    // The window loaded before august.pdf landed; the refetch sees it.
    let landed = false
    server.use(
      http.get(`${API}/imports`, () =>
        HttpResponse.json(landed
          ? { total: 2, data: [newer, { ...older, can_undo: false, undo_blocked_by: 4 }] }
          : { total: 1, data: [older] }),
      ),
      http.post(`${API}/imports/3/undo`, () => {
        landed = true
        return HttpResponse.json({ error: 'this import cannot be undone: newer observation', code: 'IMPORT_NOT_UNDOABLE' }, { status: 409 })
      }),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Undo import' }))
    fireEvent.click(screen.getByRole('button', { name: 'Yes, undo import' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(/newer import into this account has to be undone first/)
    expect(alert).not.toHaveTextContent(/cannot be undone|close and reopen/i)
    expect(await screen.findByText(/To undo this one, first undo/)).toHaveTextContent(/“august\.pdf”/)
    expect(screen.queryByRole('button', { name: 'Yes, undo import' })).not.toBeInTheDocument()
    // Only the newer import offers Undo now.
    expect(screen.getAllByRole('button', { name: 'Undo import' })).toHaveLength(1)
  })

  it('names the newer import that must be undone first, then unblocks the older one (#522)', async () => {
    const newer = {
      job_id: 6, source: 'pdf', file_name: 'june.pdf', imported_at: '2026-07-02T00:00:00Z',
      rows_total: 1, rows_imported: 1, rows_duplicate: 0, rows_error: 0, reconciled: null, can_undo: true,
    }
    const older = {
      job_id: 5, source: 'pdf', file_name: 'may.pdf', imported_at: '2026-06-02T00:00:00Z',
      rows_total: 2, rows_imported: 2, rows_duplicate: 0, rows_error: 0, reconciled: null,
      can_undo: false, undo_blocked_by: 6,
    }
    let undoneNewer = false
    server.use(
      http.get(`${API}/imports`, () =>
        HttpResponse.json({
          total: 2,
          data: undoneNewer
            ? [{ ...newer, can_undo: false, undone_at: '2026-08-01T00:00:00Z', rows_undone: 1 }, { ...older, can_undo: true, undo_blocked_by: undefined }]
            : [newer, older],
        }),
      ),
      http.post(`${API}/imports/6/undo`, () => {
        undoneNewer = true
        return HttpResponse.json({ data: { ...newer, can_undo: false, undone_at: '2026-08-01T00:00:00Z', rows_undone: 1 } })
      }),
    )
    renderModal()
    expect(await screen.findByText(/To undo this one, first undo/)).toHaveTextContent(/“june\.pdf”/)
    // Only the newer import offers Undo; the older one explains instead.
    expect(screen.getAllByRole('button', { name: 'Undo import' })).toHaveLength(1)

    fireEvent.click(screen.getByRole('button', { name: 'Undo import' }))
    fireEvent.click(screen.getByRole('button', { name: 'Yes, undo import' }))
    expect(await screen.findByText(/1 transaction removed/)).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText(/To undo this one, first undo/)).not.toBeInTheDocument())
    expect(screen.getAllByRole('button', { name: 'Undo import' })).toHaveLength(1)
  })

  it('degrades to a quiet message when history fails to load', async () => {
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ error: 'x', code: 'X' }, { status: 500 })))
    renderModal()
    expect(await screen.findByText(/Couldn’t load import history/)).toBeInTheDocument()
  })

  it('blocks a duplicate AI extraction with an explicit override', async () => {
    let calls = 0
    server.use(
      http.post(`${API}/imports`, async ({ request }) => {
        calls++
        const form = await request.formData()
        if (form.get('allow_duplicate') !== 'true') {
          return HttpResponse.json(
            { error: 'dup', code: 'DUPLICATE_STATEMENT', prior: { job_id: 1 } },
            { status: 409 },
          )
        }
        return HttpResponse.json({
          data: aiJob({
            committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
            total_rows: 0, new_count: 0, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
            rows: [],
          }),
        })
      }),
    )
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent to api.openai.com/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    expect(await screen.findByText(/already imported this exact file/)).toBeInTheDocument()
    fireEvent.click(screen.getByText('Read it again', { selector: 'summary' }))
    fireEvent.click(screen.getByRole('button', { name: 'Read again' }))
    await waitFor(() => expect(calls).toBe(2))
    await waitFor(() => expect(screen.queryByText(/already imported this exact file/)).not.toBeInTheDocument())
  })

  it('says to connect AI in Settings first when none is connected, and sends nothing', async () => {
    let sent = 0
    server.use(
      http.get(`${API}/ai/settings`, () =>
        HttpResponse.json({ data: { can_manage: true, version: 'v0', connections: [], use_cases: [] } }),
      ),
      http.post(`${API}/imports`, () => { sent++; return HttpResponse.json({}, { status: 500 }) }),
    )
    const { container } = render(
      <MemoryRouter><ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} /></MemoryRouter>,
    )
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText('Connect one for Statement extraction in Settings first, or import a CSV file.')).toBeVisible()
    expect(screen.getByRole('link', { name: 'Open AI settings' })).toHaveAttribute('href', '/settings/ai')
    const send = screen.getByRole('button', { name: 'Send & preview' })
    expect(send).toBeDisabled()
    fireEvent.click(send)
    expect(sent).toBe(0)
  })

  it('says which assets of a statement add up, and asks only what is held back', async () => {
    const checks = (state: string) => [
      { asset: 'ACME', opening: '5', changes: '64', closing: state === 'matched' ? '69' : '70', state, rows: 1 },
      { asset: 'Example Holdings', changes: '3', state: 'unchecked', rows: 1 },
      { asset: 'IDLE', opening: '2', changes: '0', closing: '2', state: 'matched', rows: 0 },
      { asset: '', opening: '0', changes: '0', closing: '0', state: 'matched', rows: 2 },
    ]
    const preview = (state: string, blocked = '') => ({
      committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [{ line: 1, date: '2026-03-10T00:00:00Z', amount: '64', description: 'Release', symbol: 'ACME', status: 'new', confidence: 1, needs_review: false }],
      checks: checks(state),
      changes: blocked ? [{ id: 1, asset_id: 9, day: '2026-01-15T00:00:00Z', before: '69', after: '5', start: '2026-01-01T00:00:00Z', anchor: '2026-01-15T00:00:00Z', current: '69', proposed: '69', blocked }] : undefined,
      statement: {
        page_count: 1, processed_pages: 1,
        issues: state === 'different' ? [{ code: 'unbalanced', message: 'ACME goes from 5 to 70, a change of 65, but its rows add up to 64: a difference of 1.' }] : [],
      },
    })
    const jobs = [preview('matched'), preview('matched', 'Verify the entire interval back to this opening'), preview('different')]
    server.use(http.post(`${API}/imports`, () => HttpResponse.json({ data: aiJob(jobs.shift()!, 15) })))
    const { container } = renderModal()
    const read = async (name: string) => {
      fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [new File(['%PDF'], name, { type: 'application/pdf' })] } })
      fireEvent.click(await screen.findByRole('button', { name: 'Send & preview' }))
    }
    await read('right.pdf')
    expect(await screen.findByText('✓ The opening plus every change equals the closing: ACME 5 → 69, Cash $0.00 → $0.00.')).toBeVisible()
    expect(screen.getByText(/Can’t be checked, .*: Example Holdings\./)).toBeVisible()
    expect(screen.queryByRole('checkbox', { name: /The file lists everything that happened in its period/ })).not.toBeInTheDocument()
    await read('blocked.pdf')
    expect(await screen.findByRole('checkbox', { name: /The file lists everything that happened in its period/ })).toBeVisible()
    await read('wrong.pdf')
    expect(await screen.findByText(/a difference of 1\./)).toBeVisible()
    expect(screen.queryByText(/opening plus every change equals/)).not.toBeInTheDocument()
  })

  it('shows unvested share units separately and explains the extra account total', async () => {
    const preview = {
      committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 0, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [],
      positions: [{
        line: 1, symbol: 'ACME', asset_kind: 'equity', quantity: '35', as_of: '2025-12-31T00:00:00Z', confidence: 1,
        asset_status: 'existing', unvested_quantity: '15', unvested_explained: true,
        effect: { current_quantity: '50', adjustment: '-15', kind: 'pending' },
      }],
      statement: { page_count: 1, processed_pages: 1, issues: [{ code: 'incomplete', message: 'Page 2 could not be read completely: 3 of its rows were read and 1 skipped.' }] },
    }
    server.use(http.post(`${API}/imports`, () => HttpResponse.json({ data: aiJob(preview, 15) })))
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send & preview/ }))
    expect((await screen.findAllByText(/Includes 15 unvested units from this statement/)).length).toBeGreaterThan(0)
    expect(screen.queryByText(/Difference for review/)).not.toBeInTheDocument()
    expect(screen.getByText('Unvested 15')).toBeVisible()
    expect(screen.getByText(/Page 2 could not be read completely/)).toBeVisible()
  })

  it('lets the owner confirm an unmatched statement symbol before importing', async () => {
    const preview = {
      committed: false, source: 'pdf', version: 'v-local', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [{ line: 1, date: '2025-07-15T00:00:00Z', amount: '30', description: 'Release', symbol: 'EXAMPLE', status: 'new', confidence: 1, needs_review: false }],
      positions: [{ line: 1, symbol: 'EXAMPLE', name: 'Example Holdings', asset_kind: 'equity', quantity: '30', as_of: '2025-12-31T00:00:00Z', confidence: 1, asset_status: 'new' }],
      assets: [{ source: 'EXAMPLE', symbol: 'EXAMPLE', name: 'Example Holdings', asset_status: 'new', in_account: false, needs_confirmation: true }],
      account_assets: [{ symbol: 'ACME', name: 'Example Holdings' }],
    }
    const revised = {
      ...preview,
      rows: [{ ...preview.rows[0], symbol: 'ACME' }],
      positions: [{ ...preview.positions[0], symbol: 'ACME', asset_status: 'existing' }],
      assets: [{ source: 'EXAMPLE', symbol: 'ACME', name: 'Example Holdings', asset_status: 'existing', in_account: true, needs_confirmation: false }],
      version: 'v-chosen',
    }
    const bodies: Array<Record<string, unknown>> = []
    server.use(
      http.post(`${API}/imports`, () => HttpResponse.json({ data: aiJob(preview, 12) })),
      http.post(`${API}/imports/12/commit`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        return HttpResponse.json({ data: revised })
      }),
    )
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send & preview/ }))
    const field = await screen.findByLabelText('Symbol for Example Holdings')
    expect(field).toHaveValue('EXAMPLE')
    // The suggestion alone is not an answer.
    expect(screen.getByRole('button', { name: 'Import 1 new' })).toBeDisabled()
    fireEvent.change(field, { target: { value: 'acme' } })
    fireEvent.blur(field)
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toMatchObject({ preview: true, symbols: { EXAMPLE: 'ACME' } })
    expect(await screen.findByText(/matches your holding/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Import 1 new' })).toBeEnabled()
    // A match stays open to change until the import is saved.
    fireEvent.click(screen.getByRole('button', { name: 'Change symbol for Example Holdings' }))
    const again = screen.getByLabelText('Symbol for Example Holdings')
    fireEvent.change(again, { target: { value: 'other' } })
    fireEvent.blur(again)
    await waitFor(() => expect(bodies).toHaveLength(2))
    expect(bodies[1]).toMatchObject({ preview: true, symbols: { EXAMPLE: 'OTHER' } })
  })

  it('takes a one-word name as the ticker only after a click', async () => {
    const preview = {
      committed: false, source: 'pdf', version: 'v1', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [{ line: 1, date: '2025-07-15T00:00:00Z', amount: '30', description: 'Release', symbol: 'ACME', status: 'new', confidence: 1, needs_review: false }],
      assets: [{ source: 'ACME', symbol: 'ACME', name: 'ACME', asset_status: 'new', needs_confirmation: true }],
    }
    const bodies: Array<Record<string, unknown>> = []
    server.use(
      http.post(`${API}/imports`, () => HttpResponse.json({ data: aiJob(preview, 12) })),
      http.post(`${API}/imports/12/commit`, async ({ request }) => {
        bodies.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: { ...preview, version: 'v2', assets: [{ ...preview.assets[0], needs_confirmation: false }] } })
      }),
    )
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]') as HTMLInputElement, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send & preview/ }))
    expect(await screen.findByLabelText('Symbol for ACME')).toHaveValue('ACME')
    expect(screen.getByRole('button', { name: 'Import 1 new' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Use this ticker' }))
    expect(await screen.findByText(/not in this account yet/)).toBeInTheDocument()
    expect(bodies[0]).toMatchObject({ preview: true, symbols: { ACME: 'ACME' } })
    expect(screen.getByRole('button', { name: 'Import 1 new' })).toBeEnabled()
  })

  it('a commit refused as already imported drops the preview and refreshes history (#649)', async () => {
    let historyCalls = 0
    server.use(
      http.get(`${API}/imports`, () => {
        historyCalls++
        return HttpResponse.json({ data: [], total: 0 })
      }),
      http.post(`${API}/imports`, () =>
        HttpResponse.json({
          data: aiJob({
            committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
            total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
            rows: [{ line: 1, date: '2026-05-15T00:00:00Z', amount: '-4.5', description: 'Coffee', status: 'new', confidence: 0.9, needs_review: false }],
          }),
        }),
      ),
      http.post(`${API}/imports/:id/commit`, () =>
        HttpResponse.json({ error: 'import job is not pending', code: 'IMPORT_JOB_NOT_PENDING' }, { status: 409 }),
      ),
    )
    const { container } = renderModal()
    await waitFor(() => expect(historyCalls).toBe(1))
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent to api.openai.com/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    fireEvent.click(await screen.findByRole('button', { name: 'Import 1 new' }))
    expect(await screen.findByText(/already imported, from another tab or an earlier attempt/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Import 1 new' })).not.toBeInTheDocument()
    await waitFor(() => expect(historyCalls).toBeGreaterThanOrEqual(2))
  })

  it.each([
    { quantity: '90', valid: true },
    { quantity: '0', valid: false },
  ])('enables a holdings-only import exactly when the holding was validated ($valid)', async ({ quantity, valid }) => {
    const position = {
      line: 1, symbol: 'VTI', asset_kind: 'fund', quantity, as_of: '2026-05-31',
      confidence: 0.95, needs_review: false,
      ...(valid
        ? { effect: { current_quantity: '0', adjustment: quantity, kind: 'opening_balance' } }
        : { error: 'unreadable quantity' }),
    }
    server.use(http.post(`${API}/imports`, () =>
      HttpResponse.json({ data: aiJob({
        committed: false, source: 'pdf', mapping: {}, headers: [], total_rows: 0, new_count: 0,
        duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0, rows: [],
        positions: [position],
      }, 12) }),
    ))
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'holdings.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent to api.openai.com/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    expect(await screen.findByText(/No separate cash balance was verified/)).toBeVisible()
    if (valid) {
      expect(screen.getByRole('button', { name: 'Save statement' })).toBeEnabled()
    } else {
      expect(screen.getByRole('button', { name: 'Import 0 new' })).toBeDisabled()
    }
  })

  it('previews and commits a statement with holdings and no new transactions', async () => {
    const holdings = [
      { line: 1, symbol: 'VTI', asset_kind: 'fund', quantity: '12.5', as_of: '2026-05-31T00:00:00Z',
        confidence: 0.95, needs_review: false, asset_status: 'new',
        effect: { current_quantity: '0', adjustment: '12.5', kind: 'opening_balance' } },
      { line: 2, symbol: 'BAD', asset_kind: 'fund', quantity: '0', as_of: '2026-05-31T00:00:00Z',
        confidence: 0.9, needs_review: false, error: 'unparseable quantity "lots"' },
    ]
    const commit = vi.fn(() => HttpResponse.json({ data: {
      committed: true, source: 'pdf', total_rows: 0, new_count: 0, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0, rows: [], positions: holdings,
    } }))
    server.use(
      http.post(`${API}/imports/11/commit`, commit),
      http.post(`${API}/imports`, () =>
        HttpResponse.json({
          data: aiJob({
            committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
            total_rows: 0, new_count: 0, duplicate_count: 0, error_count: 0, review_count: 1, inserted_count: 0,
            rows: [],
            closing_balance: {
              symbol: 'USD', reported: '1100.00', as_of: '2026-05-31T00:00:00Z',
              effect: { current_quantity: '100', adjustment: '1000', kind: 'opening_balance' },
            },
            positions: holdings,
          }, 11),
        }),
      ),
    )
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent to api.openai.com/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    const section = await screen.findByRole('region', { name: 'Statement holdings' })
    expect(section).toHaveTextContent('VTI')
    expect(section).toHaveTextContent('new asset')
    expect(section).toHaveTextContent('Opening balance +12.5')
    expect(section).toHaveTextContent('Opening balance $1,000.00')
    expect(section).toHaveTextContent('unparseable quantity "lots" — skipped')
    fireEvent.click(screen.getByRole('button', { name: 'Save statement' }))
    await waitFor(() => expect(commit).toHaveBeenCalledOnce())
    const left = await screen.findByRole('region', { name: 'Not imported' })
    expect(left).toHaveTextContent('BAD')
    expect(left).toHaveTextContent('unparseable quantity "lots"')
    expect(left).not.toHaveTextContent('VTI')
  })

  it('sends only after explicit preview click, binds the config version, and polls a resumable job to preview', async () => {
    const formSeen: Record<string, string> = {}
    let polls = 0
    const preview = {
      committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [{ line: 1, page: 1, source_text: '05/15 Coffee -4.50', source_locator: 'p1:line 3', date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new', confidence: 0.95, needs_review: false }],
      statement: {
        institution: 'Example Bank', account_last4: '1234', currency: 'USD', period_start: '2026-05-01', period_end: '2026-05-31',
        page_count: 1, processed_pages: 1, pages: [{ page: 1, kind: 'transactions', complete: true, text_available: true }],
      },
    }
    server.use(
      http.post(`${API}/imports`, async ({ request }) => {
        const form = await request.formData()
        form.forEach((v, k) => { if (k !== 'file') formSeen[k] = String(v) })
        return HttpResponse.json({ data: {
          id: 21, account_id: fx.account1.id, status: 'processing', phase: 'extracting', source: 'pdf',
          file_name: 'stmt.pdf', dispatch_state: 'may_have_sent', rows_total: 0,
          created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z',
        } }, { status: 202 })
      }),
      http.get(`${API}/imports/21`, () => {
        polls++
        return HttpResponse.json({ data: {
          ...aiJob(preview as Record<string, unknown>, 21),
          content_hash: 'abc123def456abc123def456abc123def456abc123def456abc123def456abcd',
        } })
      }),
    )
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent to api.openai.com/)).toBeInTheDocument()
    expect(screen.getByText(/real host/i)).toBeInTheDocument()
    expect(formSeen.consent).toBeUndefined()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    expect(await screen.findByText('Statement preview')).toBeVisible()
    expect(screen.getByText('Example Bank')).toBeInTheDocument()
    expect(screen.getByText('1 / 1')).toBeInTheDocument()
    expect(screen.getByText('“05/15 Coffee -4.50”')).toBeInTheDocument()
    expect(screen.getByText('[p1:line 3]')).toBeInTheDocument()
    expect(polls).toBeGreaterThanOrEqual(1)
    expect(formSeen).toMatchObject({ consent: 'true', config_version: 'v1' })
  })

  it('shows the steps from the click and the pages as they are read', async () => {
    const reading = { ...aiJob({}, 22), status: 'processing', phase: 'extracting', file_name: 'long.pdf', preview: undefined }
    let phase = 'extracting'
    let release = () => {}
    const upload = new Promise<void>((resolve) => { release = resolve })
    server.use(
      http.post(`${API}/imports`, async () => {
        await upload
        return HttpResponse.json({ data: reading }, { status: 202 })
      }),
      http.get(`${API}/imports/22`, () => HttpResponse.json({ data: { ...reading, phase, statement: { processed_pages: 3, page_count: 9 } } })),
    )
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [new File(['%PDF'], 'long.pdf', { type: 'application/pdf' })] } })
    fireEvent.click(await screen.findByRole('button', { name: /Send & preview/ }))
    // In the heading, which stays in view while the form scrolls.
    const heading = within(container.querySelector('header')!)
    expect(await heading.findByRole('list', { name: 'Import progress' })).toBeVisible()
    expect(screen.getAllByRole('button', { name: 'Close' })[0]).toBeDisabled()
    release()
    expect(await heading.findByText(/Reading “long.pdf” · 3 of 9 pages… You can close this window/)).toBeVisible()
    expect(heading.getByText('Read').closest('li')).toHaveAttribute('aria-current', 'step')
    phase = 'checking'
    await waitFor(() => expect(heading.getByText('Check').closest('li')).toHaveAttribute('aria-current', 'step'), { timeout: 4000 })
  })

  describe('reading a failed file again', () => {
    const previewed = {
      committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [{ line: 1, date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new', confidence: 0.95, needs_review: false }],
    }
    const failedJob = (file: string, more: Record<string, unknown> = {}) => ({
      ...aiJob({}, 25), preview: undefined, status: 'failed', phase: 'failed', file_name: file, error_code: 'incomplete',
      error_message: 'The provider response was cut off before the statement was complete. Choose the file again only if you intend a new request.', ...more,
    })
    const pdf = (name: string, body = name) => new File([body], name, { type: 'application/pdf' })
    const fileInput = () => screen.getByLabelText<HTMLInputElement>('File', { selector: 'input[type="file"]' })
    const openOn = (job: object) => render(
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} initialJob={job as ImportJob} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    // Answers with these in turn and counts the requests.
    const answer = (...jobs: Record<string, unknown>[]) => {
      const sent = { count: 0 }
      server.use(http.post(`${API}/imports`, () => HttpResponse.json({ data: jobs[sent.count++] })))
      return sent
    }

    it('asks for the file when this tab does not have it, and reads it', async () => {
      const sent = answer(aiJob(previewed, 26))
      openOn(failedJob('march.pdf', { content_hash: 'f'.repeat(64) }))
      const alert = screen.getByRole('alert')
      expect(alert).toHaveTextContent(/Choose “march.pdf” again.*Offbook does not keep the file/)
      expect(alert).toHaveTextContent('was cut off before the statement was complete')
      expect(alert).not.toHaveTextContent(/only if you intend/)
      expect(screen.queryByRole('button', { name: 'Preview' })).toBeNull()
      expect(screen.queryByRole('button', { name: 'Import' })).toBeNull()
      expect(screen.getByRole('button', { name: 'Send & preview' })).toBeDisabled()
      // Another file than the one that failed is as good.
      fireEvent.change(fileInput(), { target: { files: [pdf('march-new.pdf')] } })
      expect(await screen.findByText(/“march-new.pdf” · 1 KB/)).toBeVisible()
      expect(sent.count).toBe(0)
      fireEvent.click(screen.getByRole('button', { name: 'Send & preview' }))
      expect(await screen.findByRole('button', { name: 'Import 1 new' })).toBeEnabled()
      expect(sent.count).toBe(1)
    })

    it('has the file at hand while the tab stays open, and sends it only after the click', async () => {
      const file = pdf('april.pdf')
      const hash = (await hashFileHex(file))!
      const sent = answer(failedJob('april.pdf', { content_hash: hash }), aiJob(previewed, 27))
      const first = renderModal()
      fireEvent.change(fileInput(), { target: { files: [file] } })
      fireEvent.click(await screen.findByRole('button', { name: 'Send & preview' }))
      // In the same window the file is still chosen.
      expect(await screen.findByRole('alert')).toHaveTextContent(/“april.pdf” is still here/)
      expect(screen.getByRole('button', { name: 'Send & preview' })).toBeEnabled()
      first.unmount()

      openOn(failedJob('april.pdf', { content_hash: hash }))
      expect(screen.getByRole('alert')).toHaveTextContent(/“april.pdf” is still here/)
      expect(await screen.findByText(/“april.pdf” · 1 KB/)).toBeVisible()
      expect(sent.count).toBe(1)
      fireEvent.click(screen.getByRole('button', { name: 'Send & preview' }))
      expect(await screen.findByRole('button', { name: 'Import 1 new' })).toBeEnabled()
      expect(sent.count).toBe(2)
    })

    it('starts from the history too', async () => {
      server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [], failed: [failedJob('may.pdf')] })))
      renderModal()
      expect(await screen.findByText('Could not be read')).toBeVisible()
      expect(screen.getByText('may.pdf')).toBeVisible()
      expect(screen.getByText(/was cut off before the statement was complete/)).not.toHaveTextContent(/only if you intend/)
      fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
      expect(screen.getByRole('alert')).toHaveTextContent(/Choose “may.pdf” again/)
      expect(screen.getByRole('button', { name: 'Send & preview' })).toBeVisible()
    })

    it('takes the same file again, and forgets it with the account', async () => {
      const second = { ...fx.account1, id: 2, name: 'Second account' }
      render(<ImportTransactionsModal accounts={[fx.account1, second]} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} />)
      const input = fileInput()
      // A browser reports a choice only when the value changes.
      const cleared = vi.spyOn(input, 'value', 'set')
      fireEvent.change(input, { target: { files: [pdf('june.pdf')] } })
      await screen.findByText('Send to this destination')
      expect(cleared).not.toHaveBeenCalled()
      fireEvent.click(input)
      expect(cleared).toHaveBeenLastCalledWith('')
      cleared.mockClear()
      fireEvent.change(screen.getByLabelText('Account'), { target: { value: String(second.id) } })
      expect(cleared).toHaveBeenLastCalledWith('')
      expect(screen.queryByText('Send to this destination')).toBeNull()
    })

    it('says so when the chosen file changed on the disk', async () => {
      const file = pdf('july.pdf')
      server.use(http.post(`${API}/imports`, () => HttpResponse.error()))
      renderModal()
      fireEvent.change(fileInput(), { target: { files: [file] } })
      await screen.findByText('Send to this destination')
      vi.spyOn(file, 'slice').mockReturnValue({ arrayBuffer: () => Promise.reject(new DOMException('changed', 'NotReadableError')) } as unknown as Blob)
      fireEvent.click(screen.getByRole('button', { name: 'Send & preview' }))
      expect(await screen.findByRole('alert')).toHaveTextContent('This file was changed or moved after you chose it. Choose it again.')
    })
  })

  it('does not offer CSV buttons while a statement is read', async () => {
    const reading = { ...aiJob({}, 28), status: 'processing', phase: 'extracting', preview: undefined }
    server.use(http.get(`${API}/imports/28`, () => HttpResponse.json({ data: reading })))
    render(<ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} initialJob={reading as ImportJob} onClose={vi.fn()} onImported={vi.fn()} />)
    expect(await screen.findByRole('list', { name: 'Import progress' })).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Import' })).toBeNull()
  })

  it('resumes an active preview from history and discards only that preview', async () => {
    const preview = {
      committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [{ line: 1, page: 1, date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new', confidence: 0.95, needs_review: false }],
    }
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({
        data: [], total: 0,
        active: [{ ...aiJob(preview, 31), preview: undefined, summary: { state: 'ready', statement_date: '2026-05-31', period_start: '2026-05-01', period_end: '2026-05-31', new_count: 1, closing_balance: '95.50', currency: 'USD' } }],
      })),
      http.get(`${API}/imports/31`, () => HttpResponse.json({ data: { ...aiJob(preview, 31), summary: { state: 'ready', statement_date: '2026-05-31', period_start: '2026-05-01', period_end: '2026-05-31', new_count: 1, closing_balance: '95.50', currency: 'USD' } } })),
      http.post(`${API}/imports/31/discard`, () => HttpResponse.json({
        data: { id: 31, status: 'failed', phase: 'discarded', source: 'pdf', dispatch_state: 'received', rows_total: 1, error_code: 'discarded', error_message: 'Preview discarded by the user.', created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:01Z' },
      })),
    )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: /stmt\.pdf/ }))
    // The list says that it waits; the preview itself is asked for now.
    expect(await screen.findByRole('button', { name: 'Import 1 new' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Discard preview' }))
    expect(await screen.findByText('Preview discarded. Nothing was posted to your ledger.')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Import 1 new' })).not.toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Pending statements' })).toBeVisible()
  })

  it('omits a missing posting date and keeps real posting and transaction dates (#968)', async () => {
    const preview = {
      committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 2, new_count: 2, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [
        { line: 1, date: '2026-05-15T00:00:00Z', amount: '-4.50', description: 'Coffee', status: 'new', confidence: 0.99, needs_review: false },
        { line: 2, date: '2026-05-14T00:00:00Z', posted_date: '2026-05-18T00:00:00Z', amount: '-12.00', description: 'Lunch', status: 'new', confidence: 0.99, needs_review: false },
      ],
    }
    server.use(
      http.post(`${API}/imports`, () => HttpResponse.json({ data: aiJob(preview, 51) })),
    )
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent to api.openai.com/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    expect(await screen.findByRole('button', { name: 'Import 2 new' })).toBeEnabled()

    const coffeeRow = screen.getByText('Coffee').closest('tr')!
    expect(coffeeRow).not.toBeNull()
    expect(coffeeRow).not.toHaveTextContent(/Posted|1901|1900/)
    const coffeeTimes = Array.from(coffeeRow.querySelectorAll('time')).map((el) => el.getAttribute('datetime'))
    expect(coffeeTimes.length).toBeGreaterThan(0)
    expect(coffeeTimes.every((date) => date === '2026-05-15')).toBe(true)

    const lunchRow = screen.getByText('Lunch').closest('tr')!
    expect(lunchRow).not.toBeNull()
    expect(lunchRow).not.toHaveTextContent(/1901|1900/)
    expect(lunchRow).toHaveTextContent('Posted')
    const lunchTimes = Array.from(lunchRow.querySelectorAll('time')).map((el) => el.getAttribute('datetime'))
    expect(lunchTimes.filter((date) => date === '2026-05-14').length).toBeGreaterThan(0)
    expect(lunchTimes.filter((date) => date === '2026-05-18')).toHaveLength(1)
    expect(document.body).not.toHaveTextContent('1901')
  })

  it('does not ask for an acknowledgement and sends the preview version', async () => {
    const bodies: Array<Record<string, unknown>> = []
    const preview = {
      version: 'preview-v1',
      committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [{ line: 1, page: 1, date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new', confidence: 0.98, needs_review: false }],
      statement: {
        page_count: 1, processed_pages: 1,
        issues: [{ code: 'source_unverified', message: 'Line 1 needs a source check.', page: 1 }],
      },
    }
    server.use(
      http.post(`${API}/imports`, () => HttpResponse.json({ data: aiJob(preview, 45) })),
      http.post(`${API}/imports/45/commit`, async ({ request }) => {
        bodies.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: { committed: true, source: 'pdf', total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 1, rows: [] } })
      }),
    )
    const onClose = vi.fn()
    const { container } = render(
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={onClose} onImported={vi.fn()} />,
    )
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent to api.openai.com/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    const submit = await screen.findByRole('button', { name: 'Import 1 new' })
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    fireEvent.click(submit)
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toEqual({ version: 'preview-v1' })
    await waitFor(() => expect(onClose).toHaveBeenCalled())
  })

  it('keeps Import available when the preview has notices', async () => {
    const preview = {
      committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: [{ line: 1, page: 1, date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new', confidence: 0.95, needs_review: false }],
      statement: {
        page_count: 2, processed_pages: 1,
        issues: [{ code: 'page_missing', message: 'Page 2 is missing from the extraction.', page: 2 }],
      },
    }
    server.use(http.post(`${API}/imports`, () => HttpResponse.json({ data: aiJob(preview, 44) })))
    const { container } = renderModal()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent to api.openai.com/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    expect(await screen.findByText(/Page 2 is missing from the extraction/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Import 1 new' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Discard preview' })).toBeInTheDocument()
  })
})

describe('ImportTransactionsModal holdings file (#720)', () => {
  it('shows only the holdings and saves them', async () => {
    const seen = csvImports(() => ({ preview: {
        source: 'csv', mapping: { date: '', amount: '', description: '' }, headers: ['Symbol', 'Quantity'],
        total_rows: 0, new_count: 0, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0, rows: [],
        positions: [{
          line: 2, symbol: 'VTI', asset_kind: 'fund', quantity: '12.5', as_of: '2026-05-31T00:00:00Z', confidence: 1, needs_review: false,
          asset_status: 'existing', effect: { current_quantity: '10', adjustment: '2.5', kind: 'pending' },
        }],
    } }))
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [new File(['Symbol,Quantity\nVTI,12.5\n'], 'positions.csv', { type: 'text/csv' })] } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByRole('region', { name: 'Statement holdings' })).toHaveTextContent('Difference for review (no entry) +2.5')
    expect(screen.getByText('1 holding read')).toBeInTheDocument()
    expect(screen.queryByText('Flip signs')).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'Description and source' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Save holdings' }))
    await waitFor(() => expect(seen.map((s) => s.step)).toEqual(['read', 'import']))
  })

  const choose = (container: HTMLElement) => {
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [new File(['Symbol,Quantity\nVTI,12.5\n'], 'positions.csv', { type: 'text/csv' })] } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
  }

  it('reports what the file leaves out as sold only when the owner says so', async () => {
    const seen = csvImports(({ review }) => ({ preview: {
        source: 'csv', mapping: { date: '', amount: '', description: '' }, headers: ['Symbol', 'Quantity'],
        version: review.absent_sold ? 'whole' : 'part',
        total_rows: 0, new_count: 0, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0, rows: [],
        positions: [{
          line: 2, symbol: 'VTI', asset_kind: 'fund', quantity: '12.5', as_of: '2026-05-31T00:00:00Z', confidence: 1, needs_review: false,
          asset_status: 'existing', effect: { current_quantity: '12.5', adjustment: '0', kind: '' },
        }],
        absent: [{ symbol: 'OLD', quantity: '3' }],
    } }))
    const { container } = renderModal()
    choose(container)
    const left = await screen.findByRole('region', { name: 'Holdings not in this file' })
    expect(left).toHaveTextContent('OLD (3)')
    const sold = screen.getByRole('checkbox', { name: /this was sold/ })
    expect(sold).not.toBeChecked()
    fireEvent.click(sold)
    await waitFor(() => expect(screen.getByRole('checkbox', { name: /this was sold/ })).toBeChecked())
    fireEvent.click(await screen.findByRole('button', { name: 'Save holdings' }))
    await waitFor(() => expect(seen.map((s) => s.review)).toEqual([{}, { absent_sold: true }, { absent_sold: true, version: 'whole' }]))
  })
})

describe('ImportTransactionsModal CSV amount signs (#542)', () => {
  const card = { ...fx.account1, id: 77, name: 'Visa', account_type: 'credit_card' as const }

  // cardFile answers with rows whose sign follows the owner's choice, and with
  // the columns that were chosen.
  function cardFile(columns: Record<string, string> = { date: 'Date', amount: 'Amount', description: 'Description' }) {
    return ({ review }: Step) => {
      const flip = !!review.flip_signs
      const sign = (v: string) => (flip ? (v.startsWith('-') ? v.slice(1) : `-${v}`) : v)
      return { preview: {
        source: 'csv', mapping: { ...columns, flip_sign: flip || undefined }, headers: ['Date', 'Description', 'Amount'],
        total_rows: 3, new_count: 3, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
        rows: [
          { line: 2, date: '2026-05-15', description: 'Restaurant', amount: sign('54.2'), status: 'new', confidence: 1, needs_review: false },
          { line: 3, date: '2026-05-16', description: 'Groceries', amount: sign('120.35'), status: 'new', confidence: 1, needs_review: false },
          { line: 4, date: '2026-05-20', description: 'Payment thank you', amount: sign('-500'), status: 'new', confidence: 1, needs_review: false },
        ],
      } }
    }
  }

  function pickCSV(container: HTMLElement) {
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['Date,Description,Amount\n'], 'visa.csv', { type: 'text/csv' })] } })
  }

  it('checks a candidate and the previous adjustment together before saving the revised preview', async () => {
    const saved = vi.fn()
    csvImports(({ step, review }) => {
      if (step === 'import') saved(review)
      const linked = review.matches?.[3] === 19
      const related = review.related?.[0] === 33
      const day = '2026-04-01'
      const changes = [{
        day, id: 7, start: day, asset_id: 1, before: '1000', after: '1060', proof: 'Opening on line 2',
        blocked: related && linked ? '' : 'Check supporting entries', current: '1030', proposed: related ? '1030' : '1090',
        adjustments: [{ day: '2026-04-30', id: 33, observation_id: 9, reason: 'Check the statement', before: '100', after: related ? '40' : '100' }],
      }]
      return { preview: { source: 'csv', total_rows: 2, new_count: 0, duplicate_count: linked ? 1 : 0,
        version: related ? 'revised' : 'initial', changes, evidence_count: 2, mapping: {}, rows: [
          { date: day, line: 2, amount: '1060', description: 'Opening balance', status: 'report', activity: 'opening' },
          { date: day, line: 3, amount: '-10', description: 'Lunch', status: linked ? 'duplicate' : 'review', candidates: [{ id: 19, source: 'plaid' }] },
        ] } }
    })
    const { container } = render(<ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />)
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    fireEvent.change(await screen.findByLabelText('Handle line 3'), { target: { value: '19' } })
    await waitFor(() => expect(screen.getByLabelText('Handle line 3')).toHaveValue('19'))
    fireEvent.change(screen.getByLabelText('Adjustment #33'), { target: { value: 'related' } })
    await waitFor(() => expect(document.body).toHaveTextContent(/100( [A-Z]+)? → 40/))
    expect(saved).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(saved).toHaveBeenCalledWith(expect.objectContaining({ version: 'revised', matches: { 3: 19 }, related: [33] })))
  })

  it('shows lines that add up to one bank entry together, with one choice for all', async () => {
    const asked = vi.fn()
    const fits = [
      { id: 19, source: 'plaid', description: 'Distribution', day: '2025-03-09', total: '20' },
      { id: 21, source: 'plaid', description: 'Distribution', day: '2025-03-11', total: '20' },
    ]
    csvImports(({ review }) => {
      asked(review.matches)
      const match = review.matches?.[3]
      return { preview: { source: 'csv', total_rows: 2, new_count: 0, duplicate_count: 0, version: 'v', mapping: {},
        rows: [[3, '12'], [4, '8']].map(([line, amount]) => ({
          date: '2025-03-10', line, amount, symbol: 'ACME', description: `Release ${line}`, together: [3, 4], candidates: fits,
          ...(match ? { status: 'duplicate', match } : { status: 'review', error: 'Check the matching entry' }),
        })) } }
    })
    const { container } = render(<ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />)
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    const choice = await screen.findByLabelText('Handle lines 3, 4')
    expect(screen.getAllByText('Your ledger may have this already. Is it the same transaction?')).toHaveLength(1)
    expect(choice).toHaveTextContent('Same as #19 · Your bank · Distribution · 20 shares on 2025-03-09')
    fireEvent.change(choice, { target: { value: '21' } })
    expect(await screen.findByText(/which the bank already recorded on/)).toHaveTextContent('These lines add up to 20 ACME, which the bank already recorded on Mar 11, 2025. The shares count once.')
    expect(asked).toHaveBeenLastCalledWith({ 3: 21, 4: 21 })
  })

  it('leaves out what a card statement does not list, as a group or one by one', async () => {
    const saved = vi.fn()
    const entries = [
      { id: 11, date: '2026-03-06', amount: '-100', description: 'Shoe Shop', like: { date: '2026-03-02', description: 'SHOES' }, on: true },
      { id: 12, date: '2026-03-09', amount: '-40', description: 'Grocer', like: { date: '2026-03-05', description: 'GROCER' }, on: true },
      { id: 13, date: '2026-03-10', amount: '-7', description: 'Mystery', on: false },
      { id: 14, date: '2026-03-30', amount: '-9', description: 'Tea', like: { date: '2026-03-28', description: 'TEA' }, open: true, on: false },
    ]
    csvImports(({ step, review }) => {
      if (step === 'import') saved(review)
      return { preview: { source: 'csv', total_rows: 1, new_count: 1, duplicate_count: 0, version: 'v', mapping: {},
        rows: [
          { date: '2026-03-12', line: 2, amount: '-20', description: 'Books', status: 'new' },
          { date: '2026-03-02', line: 3, amount: '-100', description: 'SHOES', status: 'duplicate', match: 10, candidates: [{ id: 10, source: 'plaid' }] },
        ],
        not_listed: { verified: true, entries: entries.map(({ on, ...e }) => ({ ...e, leave_out: review.leave_out?.includes(e.id) ?? on })) } } }
    })
    const { container } = render(<ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />)
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    const all = await screen.findByRole('checkbox', { name: /Leave out all 2 repeated entries · −\$140\.00/ })
    expect(all).toBeChecked()
    expect(screen.getByRole('button', { name: 'Import 1 new, leave out 2' })).toBeEnabled()
    // Lines that found their entry ask for nothing.
    expect(screen.queryByText('Already in your ledger?')).toBeNull()
    expect(screen.getByText('1 line is in your ledger already')).toBeVisible()
    const mystery = screen.getByRole('checkbox', { name: /Mystery.*No similar line/ })
    expect(mystery).not.toBeChecked()
    expect(screen.getByRole('checkbox', { name: /Tea.*can still be on another statement/ })).not.toBeChecked()

    fireEvent.click(screen.getByRole('checkbox', { name: /Grocer/ }))
    await waitFor(() => expect(screen.getByRole('checkbox', { name: /repeated entries/ })).toBePartiallyChecked())
    fireEvent.click(screen.getByRole('checkbox', { name: /Mystery/ }))
    await screen.findByRole('button', { name: 'Import 1 new, leave out 2' })
    await waitFor(() => expect(screen.getByRole('checkbox', { name: /Mystery/ })).toBeChecked())
    fireEvent.click(screen.getByRole('button', { name: 'Import 1 new, leave out 2' }))
    await waitFor(() => expect(saved).toHaveBeenCalledWith({ leave_out: [11, 13], version: 'v' }))
  })

  it('asks nothing about lines that the opening has already', async () => {
    const saved = vi.fn()
    csvImports(({ step, review }) => {
      if (step === 'import') saved(review)
      return { preview: { source: 'csv', total_rows: 3, new_count: 2, duplicate_count: 0, version: 'v', mapping: {}, rows: [
        { date: '2026-03-01', line: 2, amount: '300', description: 'Deposit', status: 'new', early: true },
        { date: '2026-04-01', line: 3, amount: '200', description: 'Another deposit', status: 'new', early: true },
        { date: '2026-05-10', line: 4, amount: '10', description: 'Same day', status: 'review', early: true, same_day: true, error: 'Same-day coverage is unknown' },
      ] } }
    })
    const { container } = render(<ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />)
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    const covered = (await screen.findByText('2 lines fill in the past')).closest('details')!
    expect(covered).not.toHaveAttribute('open')
    const asked = screen.getByRole('region', { name: 'Already in your ledger?' })
    expect(within(asked).getByText(/Same day/)).toBeVisible()
    expect(within(asked).queryByText(/Deposit/i)).toBeNull()
    // One that the opening missed can still change the balance.
    fireEvent.click(within(covered).getAllByRole('checkbox')[0]!)
    await waitFor(() => expect(within(covered).getAllByRole('checkbox')[0]).toBeChecked())
  })

  it('selects nothing when a card file does not prove its lines', async () => {
    csvImports(() => ({ preview: { source: 'csv', total_rows: 1, new_count: 1, duplicate_count: 0, version: 'v', mapping: {},
      rows: [{ date: '2026-03-12', line: 2, amount: '-20', description: 'Books', status: 'new' }],
      not_listed: { verified: false, entries: [{ id: 11, date: '2026-03-06', amount: '-100', description: 'Shoe Shop', like: { date: '2026-03-02', description: 'SHOES' }, leave_out: false }] } } }))
    const { container } = render(<ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />)
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByRole('checkbox', { name: /Leave out the repeated entry/ })).not.toBeChecked()
    expect(screen.getByText(/does not prove that every line was read/)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Import 1 new' })).toBeEnabled()
  })

  it('warns when a card statement reads as money in, and flipping re-previews and commits flipped', async () => {
    const seen = csvImports(cardFile())
    const onImported = vi.fn()
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={onImported} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Most rows are money in')
    expect(alert).toHaveTextContent('Money in $174.55 (2)')
    expect(alert).toHaveTextContent('Money out $500.00 (1)')
    expect(seen[0].review).toEqual({})

    fireEvent.click(screen.getByRole('checkbox', { name: 'Flip signs' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toEqual({ step: 'preview', review: { flip_signs: true } })
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $500.00 (1) · Money out $174.55 (2)')
    expect(screen.getByRole('checkbox', { name: 'Flip signs' })).toBeChecked()

    fireEvent.click(screen.getByRole('button', { name: 'Import 3 new' }))
    await waitFor(() => expect(onImported).toHaveBeenCalled())
    expect(seen[2]).toEqual({ step: 'import', review: { flip_signs: true } })
  })

  it('keeps flipped signs when the owner then changes a column', async () => {
    let columnsFlip = false
    const seen = csvImports((step) => {
      if (step.columns) columnsFlip = step.columns.flip_sign === true
      const { preview } = cardFile()({ ...step, review: { flip_signs: columnsFlip !== !!step.review.flip_signs } })
      return { preview: { ...preview, samples: [{ line: 2, values: ['2026-05-15', 'Restaurant', '54.20'] }] } }
    })
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Flip signs' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'Flip signs' })).toBeEnabled())

    fireEvent.click(screen.getByRole('button', { name: 'Edit columns', hidden: true }))
    fireEvent.change(screen.getByLabelText('Balance after each line (optional)'), { target: { value: 'Amount' } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText(/Money in/)).toHaveTextContent('Money in $500.00 (1) · Money out $174.55 (2)')
    expect(seen).toHaveLength(3)
    expect(seen[2].columns).toMatchObject({ flip_sign: true })
  })

  it('maps separate debit and credit columns and imports that reading', async () => {
    const seen = csvImports((step) => step.columns
      ? cardFile(step.columns as Record<string, string>)(step)
      : { columns: { headers: ['Posted', 'Payee', 'Out', 'In'], missing: ['amount'] } })
    const onImported = vi.fn()
    const { container } = render(
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={onImported} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('Map your columns')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('radio', { name: 'Separate debit & credit columns' }))
    fireEvent.change(screen.getByLabelText('Date'), { target: { value: 'Posted' } })
    fireEvent.change(screen.getByLabelText('Money out (debit)'), { target: { value: 'Out' } })
    fireEvent.change(screen.getByLabelText('Money in (credit)'), { target: { value: 'In' } })
    fireEvent.change(screen.getByLabelText('Description'), { target: { value: 'Payee' } })
    expect(screen.getByLabelText('Balance after each line (optional)')).toHaveValue('')
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))

    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1].columns).toEqual({ date: 'Posted', debit: 'Out', credit: 'In', description: 'Payee' })
    expect(await screen.findByText(/“Out” as money out and “In” as money in/)).toBeInTheDocument()
    // A checking account with a money-in majority isn't flagged.
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Import 3 new' }))
    await waitFor(() => expect(onImported).toHaveBeenCalled())
    expect(seen[2].step).toBe('import')
  })
})

describe('ImportTransactionsModal balances from the file', () => {
  const rows = [{ line: 2, date: '2026-06-30', description: 'Rent', amount: '-900', status: 'duplicate', confidence: 1, needs_review: false }]
  const mapping = { date: 'Date', amount: 'Amount', description: 'Description', balance: 'Balance' }

  it('shows what the balance column settles and asks nothing', async () => {
    const seen = csvImports(() => ({ preview: {
        source: 'csv', version: 'v1', mapping, headers: [], total_rows: 1, new_count: 0, duplicate_count: 1,
        error_count: 0, review_count: 0, inserted_count: 0, evidence_count: 1, rows,
        closing_balance: { symbol: 'USD', reported: '1100', as_of: '2026-06-30T00:00:00Z', effect: { current_quantity: '580', adjustment: '-10', kind: 'adjustment' } },
        balance: { before: '580', after: '1100', opening: { day: '2026-05-09T00:00:00Z', before: '0', after: '530' }, adjustments: [{ day: '2026-06-30T00:00:00Z', before: '0', after: '-10' }] },
    } }))
    const { container } = renderModal()
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [new File(['Date\n'], 'june.csv', { type: 'text/csv' })] } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    const plan = await screen.findByRole('region', { name: 'Statement holdings' })
    expect(plan).toHaveTextContent('Balance from this file')
    expect(plan).toHaveTextContent(/Closing balance \$1,100\.00 as of .*from the “Balance” column/)
    expect(plan).toHaveTextContent(/Account balance\$580\.00 → \$1,100\.00Opening balance · .*\$530\.00Adjustment · .*−\$10\.00/)
    expect(screen.queryByRole('checkbox', { name: /closing balance|entire period/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Save balance' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1].step).toBe('import')
  })
})

describe('ImportTransactionsModal unreadable rows and files (#639)', () => {
  it('lists unread rows before and after import', async () => {
    const rows = [
      { line: 2, date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new', confidence: 1, needs_review: false },
      { line: 3, date: '', amount: '', description: 'Smudged', status: 'error', error: 'unparseable date', confidence: 1, needs_review: false },
    ]
    const result = {
      committed: false, source: 'csv', version: 'v1', mapping: { date: 'Date', amount: 'Amount', description: 'Description' }, headers: ['Date', 'Amount', 'Description'],
      total_rows: 2, new_count: 1, duplicate_count: 0, error_count: 1, review_count: 0, inserted_count: 0, rows,
    }
    csvImports(({ step }) => ({ preview: { ...result, inserted_count: step === 'import' ? 1 : 0 } }))
    const onImported = vi.fn()
    const onClose = vi.fn()
    const { container } = render(
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={onClose} onImported={onImported} />,
    )
    fireEvent.change(container.querySelector('input[type="file"]')!, { target: { files: [new File(['x'], 'bank.csv', { type: 'text/csv' })] } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText(/1 row can’t be read and will be skipped/)).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Import 1 new' }))
    const left = await screen.findByRole('region', { name: 'Not imported' })
    expect(left).toHaveTextContent('Smudged')
    expect(left).toHaveTextContent('unparseable date')
    expect(onImported).toHaveBeenCalledOnce()
    expect(onClose).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(onClose).toHaveBeenCalledOnce()
  })

  function pick(container: HTMLElement) {
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['x'], 'statement.csv', { type: 'text/csv' })] } })
  }

  it('keeps a row that waits for an activity apart from a skipped one, and the notes of the file folded away', async () => {
    csvImports(() => ({ preview: {
      source: 'csv', mapping: { date: 'Date', amount: 'Amount', description: 'Description' }, headers: ['Date', 'Description', 'Amount'],
      total_rows: 1, new_count: 0, duplicate_count: 0, error_count: 1, review_count: 0, inserted_count: 0,
      rows: [{ line: 2, date: '2026-04-22', description: 'Example fund split 6:1', amount: '50', symbol: 'ABC', status: 'error', needs_activity: true, error: 'x', confidence: 1, needs_review: false }],
      notes: [{ line: 84, text: 'Prices may be delayed.' }, { line: 86, text: 'See the terms.' }],
    } }))
    const { container } = renderModal()
    pick(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByLabelText('Activity for line 2')).toHaveTextContent('Stock split')
    expect(screen.getByText('waiting')).toBeInTheDocument()
    expect(screen.queryByText('skipped')).not.toBeInTheDocument()
    const notes = screen.getByText('2 lines are notes, not transactions').closest('details')!
    expect(notes).not.toHaveAttribute('open')
    expect(notes).toHaveTextContent('Line 86 See the terms.')
    expect(screen.getByText('1 row read')).toBeInTheDocument()
  })

  it('lists an error row past the first 12 and says it will be skipped', async () => {
    const rows = Array.from({ length: 20 }, (_, i) => ({
      line: i + 2, date: '2026-09-01', description: `Row ${i + 2}`, amount: '-1.00', status: 'new', confidence: 1, needs_review: false,
    })) as Record<string, unknown>[]
    rows[16] = { line: 18, date: '', description: '', amount: '0', status: 'error', confidence: 0, needs_review: false, error: 'unparseable date "13/45/2026"' }
    csvImports(() => ({ preview: {
            source: 'csv', mapping: { date: 'Date', amount: 'Amount', description: 'Description' },
            headers: ['Date', 'Description', 'Amount'],
            total_rows: 20, new_count: 19, duplicate_count: 0, error_count: 1, review_count: 0, inserted_count: 0, rows,
    } }))
    const { container } = renderModal()
    pick(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))

    expect(await screen.findByText('unparseable date "13/45/2026"')).toBeInTheDocument()
    expect(screen.getByText('1 skipped')).toBeInTheDocument()
    expect(screen.getByText(/1 row can’t be read and will be skipped/)).toHaveTextContent('rows already imported won’t be duplicated')
    // The error row leads the sample, ahead of rows 2–13.
    const bodyRows = container.querySelectorAll('tbody tr')
    expect(bodyRows[0]).toHaveTextContent('unparseable date')
    expect(bodyRows).toHaveLength(12)
    expect(screen.getByRole('button', { name: 'Import 19 new' })).toBeEnabled()
  })

  it('lists new rows ahead of duplicates so a re-import shows what it adds', async () => {
    const rows = Array.from({ length: 20 }, (_, i) => ({
      line: i + 2, date: '2026-09-01', description: `Row ${i + 2}`, amount: '-1.00',
      status: i === 16 ? 'new' : 'duplicate', confidence: 1, needs_review: false,
    }))
    csvImports(() => ({ preview: {
            source: 'csv', mapping: { date: 'Date', amount: 'Amount', description: 'Description' },
            headers: ['Date', 'Description', 'Amount'],
            total_rows: 20, new_count: 1, duplicate_count: 19, error_count: 0, review_count: 0, inserted_count: 0, rows,
    } }))
    const { container } = renderModal()
    pick(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await screen.findByText('1 new')
    expect(container.querySelectorAll('tbody tr')[0]).toHaveTextContent('Row 18')
  })

  it('says why a CSV could not be read until another file is chosen', async () => {
    const seen = csvImports(() => ({ failed: { error_code: 'several_accounts', error_message: 'This file has more than one account. Export one account at a time.' } }))
    const { container } = renderModal()
    pick(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('“statement.csv” is still here. Read it again with the button below, or choose another file.')
    expect(alert).toHaveTextContent(/Export one account at a time/)
    // The next click uploads the file once more: a failed reading left nothing.
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1].columns).toBeUndefined()

    await screen.findByRole('alert')
    pick(container)
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })
})

describe('ImportTransactionsModal card credits (#721)', () => {
  const card = { ...fx.account1, id: 88, name: 'Visa', account_type: 'credit_card' as const }
  const cardCategories = [
    { id: 1, name: 'Groceries', slug: 'groceries', parent_id: null, is_system: true, created_at: '', updated_at: '' },
    { id: 2, name: 'Income', slug: 'income', parent_id: null, is_system: true, created_at: '', updated_at: '' },
    { id: 10, name: 'Shopping', slug: 'shopping', parent_id: null, is_system: true, created_at: '', updated_at: '' },
    { id: 11, name: 'Transfer', slug: 'transfer', parent_id: null, is_system: true, created_at: '', updated_at: '' },
  ]

  function categoriesHandler() {
    return http.get(`${API}/categories`, () => HttpResponse.json({ data: cardCategories, total: cardCategories.length }))
  }

  function previewResponse(rows: Record<string, unknown>[], overrides: Record<string, unknown> = {}) {
    return {
      preview: {
        source: 'csv', version: 'v1',
        mapping: { date: 'Date', amount: 'Amount', description: 'Description' },
        headers: ['Date', 'Description', 'Amount'],
        total_rows: rows.length, new_count: rows.filter((r) => r.status === 'new').length,
        duplicate_count: rows.filter((r) => r.status === 'duplicate').length,
        error_count: 0, review_count: 0, inserted_count: 0,
        rows, ...overrides,
      },
    }
  }

  const notCounted = 'Not counted until it has a category.'
  const refundNeeds = {
    line: 3, date: '2026-05-15', description: 'Shop refund', amount: '20', status: 'new', confidence: 1, needs_review: false,
    card_credit: { row_key: 'refund-key', detail: notCounted, needs_category: true },
  }
  const refundSelected = {
    ...refundNeeds,
    card_credit: {
      row_key: 'refund-key', detail: 'Shopping: a refund that reduces spending in Shopping.',
      category_id: 10, category_name: 'Shopping',
    },
  }
  const paymentCredit = {
    line: 4, date: '2026-05-15', description: 'Payment received', amount: '500', status: 'new', confidence: 1, needs_review: false,
    card_credit: {
      row_key: 'pay-key', detail: 'Transfer: not counted as income or spending.', category_id: 11, category_name: 'Transfer',
    },
  }
  const coffeePurchase = {
    line: 2, date: '2026-05-15', description: 'Coffee', amount: '-4.50', status: 'new', confidence: 1, needs_review: false,
  }

  function pickCSV(container: HTMLElement) {
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['Date,Description,Amount\n'], 'visa.csv', { type: 'text/csv' })] } })
  }

  it.each([0, 13])('keeps credits editable after %i other purchases and commits the CSV refund choice', async (extra) => {
    const purchases = Array.from({ length: extra + 1 }, (_, i) => ({ ...coffeePurchase, line: i + 2 }))
    const refundLine = purchases.length + 2
    const pickerName = `Category for Shop refund (line ${refundLine})`
    const importName = `Import ${purchases.length + 2} new`
    server.use(categoriesHandler())
    const seen = csvImports(({ row_categories }) => {
        const selected = row_categories?.['refund-key'] === 10
        const rows = [
          ...purchases,
          { ...(selected ? refundSelected : refundNeeds), line: refundLine },
          { ...paymentCredit, line: refundLine + 1 },
        ]
        return previewResponse(rows)
    })
    const onImported = vi.fn()
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={onImported} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))

    expect(await screen.findByText(notCounted)).toBeVisible()
    expect(screen.queryByText(/Most rows are money in/)).not.toBeInTheDocument()
    expect(screen.getByText('Transfer: not counted as income or spending.')).toBeVisible()
    expect(await screen.findByRole('button', { name: pickerName })).toBeVisible()
    expect(screen.getByRole('button', { name: importName })).toBeEnabled()
    expect(screen.getByRole('button', { name: /Category for Payment received/ })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: pickerName }))
    fireEvent.click(await screen.findByRole('option', { name: 'Shopping' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toEqual({ step: 'preview', review: {}, row_categories: { 'refund-key': 10 } })
    expect(await screen.findByText('Shopping: a refund that reduces spending in Shopping.')).toBeVisible()
    expect(screen.getByRole('button', { name: importName })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: importName }))
    await waitFor(() => expect(onImported).toHaveBeenCalledOnce())
    expect(seen).toHaveLength(3)
    expect(seen[2]).toEqual({ step: 'import', review: { version: 'v1' }, row_categories: { 'refund-key': 10 } })
  })

  it('says when the categories could not be read and offers them after a retry', async () => {
    let down = true
    server.use(
      http.get(`${API}/categories`, () => down
        ? new HttpResponse(null, { status: 500 })
        : HttpResponse.json({ data: cardCategories, total: cardCategories.length })),
    )
    csvImports(() => previewResponse([coffeePurchase, refundNeeds]))
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    const notice = (await screen.findByText('Couldn’t load your categories.')).closest('div')!
    down = false
    fireEvent.click(within(notice).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByText('Couldn’t load your categories.')).toBeNull())
    fireEvent.click(screen.getByRole('button', { name: 'Category for Shop refund (line 3)' }))
    expect(await screen.findByRole('option', { name: 'Shopping' })).toBeVisible()
  })

  it('keeps full category hierarchy, icons and colors in the preview picker', async () => {
    const styled = [
      { ...cardCategories[0], icon: 'shopping-cart', color: '#10B981' },
      { ...cardCategories[2], id: 5, name: 'Dining', slug: 'dining', icon: 'utensils', color: '#F59E0B' },
      { ...cardCategories[2], id: 6, name: 'Cafe', slug: 'dining-cafe', parent_id: 5, icon: 'landmark', color: '#3B82F6' },
      { ...cardCategories[2], id: 10, name: 'Shopping', slug: 'shopping', icon: 'gift', color: '#EC4899' },
    ]
    server.use(http.get(`${API}/categories`, () => HttpResponse.json({ data: styled, total: styled.length })))
    csvImports(() => previewResponse([coffeePurchase, refundNeeds]))
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    const picker = await screen.findByRole('button', { name: 'Category for Shop refund (line 3)' })
    expect(picker).toHaveTextContent('Choose a category…')
    fireEvent.click(picker)
    const list = screen.getByRole('listbox', { name: 'Category for Shop refund (line 3)' })
    const options = within(list).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Groceries', 'Dining', 'Cafe', 'Shopping'])
    expect(options[0].querySelector('.lucide-shopping-cart')).not.toBeNull()
    expect(options[1].querySelector('.lucide-utensils')).not.toBeNull()
    expect(options[2]).toHaveClass('pl-8')
    expect(options[2].querySelector('.lucide-landmark')).not.toBeNull()
    expect(options[2].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#3B82F6')
    expect(options[3].querySelector('.lucide-gift')).not.toBeNull()
    expect(options[3].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#EC4899')

    fireEvent.click(options[2])
    expect(picker).toHaveTextContent('Dining / Cafe')
    expect(picker.querySelector('.lucide-landmark')).not.toBeNull()
  })

  it('imports money in without a category when none is chosen', async () => {
    const cashback = {
      line: 2, date: '2026-05-15', description: 'Cashback', amount: '5', status: 'new', confidence: 1, needs_review: false,
      card_credit: { row_key: 'cash-key', detail: notCounted, needs_category: true },
    }
    server.use(categoriesHandler())
    const seen = csvImports(() => previewResponse([cashback]))
    const onImported = vi.fn()
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={onImported} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText(notCounted)).toBeVisible()
    const picker = await screen.findByRole('button', { name: 'Category for Cashback (line 2)' })
    expect(picker).toHaveTextContent('Choose a category…')
    const submit = screen.getByRole('button', { name: 'Import 1 new' })
    expect(submit).toBeEnabled()
    fireEvent.click(submit)
    await waitFor(() => expect(onImported).toHaveBeenCalledOnce())
    expect(seen[1]).toEqual({ step: 'import', review: { version: 'v1' } })
  })

  it('does not warn to flip signs when all rows are duplicates', async () => {
    const rows = [
      { ...coffeePurchase, status: 'duplicate' },
      { ...refundNeeds, status: 'duplicate', card_credit: undefined },
      { ...paymentCredit, status: 'duplicate', card_credit: undefined },
    ]
    server.use(categoriesHandler())
    csvImports(() => previewResponse(rows, { new_count: 0, duplicate_count: 3 }))
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText(/Money in/)).toBeVisible()
    expect(screen.getByText(/Money in/)).toHaveTextContent('(0)')
    expect(screen.queryByText(/Most rows are money in/)).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Category for/ })).not.toBeInTheDocument()
  })

  it('still detects reversed purchases when repayment and refund credits are mixed in', async () => {
    const reversedPurchase = {
      line: 2, date: '2026-05-15', description: 'Gourmet Coffee', amount: '4.50', status: 'new', confidence: 1, needs_review: false,
      card_credit: { row_key: 'reversed-key', detail: notCounted, needs_category: true },
    }
    const rows = [reversedPurchase, refundSelected, paymentCredit]
    server.use(categoriesHandler())
    csvImports(() => previewResponse(rows))
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Most rows are money in')
    expect(alert).toHaveTextContent('On a credit card or loan, purchases should be money out')
    expect(alert).toHaveTextContent('Money in $524.50 (3)')
  })

  it('clears a row category selection when signs are flipped and re-previews without it', async () => {
    const flippedRefund = {
      ...refundNeeds,
      amount: '-20',
      card_credit: { ...refundNeeds.card_credit, row_key: 'refund-key-flipped' },
    }
    server.use(categoriesHandler())
    const seen = csvImports(({ review, row_categories }) => {
        if (review.flip_signs) {
          return previewResponse([{ ...coffeePurchase, amount: '4.50' }, flippedRefund, { ...paymentCredit, amount: '-500' }])
        }
        const selected = row_categories?.['refund-key'] === 10
        return previewResponse([coffeePurchase, selected ? refundSelected : refundNeeds, paymentCredit])
    })
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    pickCSV(container)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Category for Shop refund (line 3)' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Shopping' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(await screen.findByText('Shopping: a refund that reduces spending in Shopping.')).toBeVisible()

    fireEvent.click(screen.getByRole('checkbox', { name: 'Flip signs' }))
    await waitFor(() => expect(seen).toHaveLength(3))
    expect(seen[2]).toEqual({ step: 'preview', review: { flip_signs: true } })
    expect(await screen.findByRole('button', { name: 'Category for Shop refund (line 3)' })).toHaveTextContent('Choose a category…')
    expect(screen.getByRole('button', { name: 'Import 3 new' })).toBeEnabled()
  })

  it('sends AI job row categories through commitImportJob separately for preview and commit', async () => {
    const previewRows = [coffeePurchase, { ...refundNeeds, line: 2, page: 1 }, { ...paymentCredit, line: 3, page: 1 }]
    const preview = {
      committed: false, source: 'pdf', version: 'v-ai', mapping: { date: '', amount: '', description: '' }, headers: [],
      total_rows: 3, new_count: 3, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
      rows: previewRows,
    }
    const previewWithRefundSelected = {
      ...preview,
      rows: [{ ...coffeePurchase, line: 1 }, { ...refundSelected, line: 2, page: 1 }, { ...paymentCredit, line: 3, page: 1 }],
    }
    const bodies: Array<Record<string, unknown>> = []
    server.use(
      categoriesHandler(),
      http.post(`${API}/imports`, () =>
        HttpResponse.json({ data: { ...aiJob(preview, 41), account_id: card.id } }),
      ),
      http.post(`${API}/imports/41/commit`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        const choices = (body.row_categories ?? {}) as Record<string, number>
        if (choices['refund-key'] !== 10) {
          return HttpResponse.json({ data: { ...preview, rows: [{ ...coffeePurchase, line: 1 }, { ...refundNeeds, line: 2, page: 1 }, { ...paymentCredit, line: 3, page: 1 }] } })
        }
        return HttpResponse.json({ data: previewWithRefundSelected })
      }),
    )
    const onImported = vi.fn()
    const { container } = render(
      <ImportTransactionsModal accounts={[card]} initialAccountID={card.id} onClose={vi.fn()} onImported={onImported} />,
    )
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['%PDF'], 'stmt.pdf', { type: 'application/pdf' })] } })
    expect(await screen.findByText(/The entire original PDF will be sent/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Send & preview/ }))
    expect(await screen.findByText(notCounted)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Import 3 new' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Category for Shop refund (line 2)' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Shopping' }))
    await waitFor(() => expect(bodies.length).toBeGreaterThanOrEqual(1))
    expect(bodies[0].preview).toBe(true)
    expect(bodies[0].row_categories).toEqual({ 'refund-key': 10 })
    expect(bodies[0].review).toBeUndefined()
    expect(await screen.findByText('Shopping: a refund that reduces spending in Shopping.')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Import 3 new' }))
    await waitFor(() => expect(onImported).toHaveBeenCalledOnce())
    const commit = bodies[bodies.length - 1]
    expect(commit.preview).toBeUndefined()
    expect(commit.version).toBe('v-ai')
    expect(commit.row_categories).toEqual({ 'refund-key': 10 })
    expect(commit.review).toBeUndefined()
  })
})

describe('Import account picker with fixed assets (#1243)', () => {
  it('leaves fixed asset accounts out of the account picker', async () => {
    const home = { ...fx.account1, id: 8, name: 'Home', account_type: 'fixed_asset' as const }
    render(
      <ImportTransactionsModal accounts={[fx.account1, home]} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    const select = await screen.findByLabelText('Account')
    const options = Array.from(select.querySelectorAll('option')).map((o) => o.textContent)
    expect(options).toEqual(['(choose an account first)', 'Checking'])
  })

  it('starts unset when opened for a fixed asset account directly', async () => {
    const home = { ...fx.account1, id: 8, name: 'Home', account_type: 'fixed_asset' as const }
    render(
      <ImportTransactionsModal accounts={[fx.account1, home]} initialAccountID={home.id} onClose={vi.fn()} onImported={vi.fn()} />,
    )
    expect(await screen.findByLabelText(/^Account/)).toHaveValue('')
    expect(screen.queryByText('Home')).toBeNull()
    expect(screen.getByText(/Choose the destination account before selecting a file/)).toBeVisible()
  })
})
