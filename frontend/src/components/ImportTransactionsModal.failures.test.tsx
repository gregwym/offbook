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

function renderModal(props: { showList?: boolean; onDismissed?: () => void } = {}) {
  return render(
    <MemoryRouter>
      <ImportTransactionsModal
        accounts={fx.accounts}
        initialAccountID={fx.account1.id}
        showList={props.showList}
        onClose={vi.fn()}
        onImported={vi.fn()}
        onUndone={vi.fn()}
        onDismissed={props.onDismissed}
      />
    </MemoryRouter>,
  )
}

function failedJob(id: number, fileName: string): ImportJob {
  return {
    id, account_id: fx.account1.id, status: 'failed', phase: 'failed', source: 'pdf', file_name: fileName,
    error_code: 'incomplete', error_message: 'The statement ended before the total.',
    dispatch_state: 'may_have_sent', rows_total: 0,
    created_at: '2026-12-30T18:00:00Z', updated_at: '2026-12-30T18:00:01Z',
  }
}

function activeJob(id: number, fileName: string): ImportJob {
  const summary: ImportSummary = {
    state: 'ready', statement_date: '2026-11-16', period_start: '2026-11-01', period_end: '2026-11-16',
    new_count: 2, closing_balance: '-100', currency: 'USD',
  }
  return {
    id, account_id: fx.account1.id, status: 'extracted', phase: 'preview', source: 'pdf', file_name: fileName,
    dispatch_state: 'received', rows_total: 2, summary,
    created_at: '2026-11-17T00:00:00Z', updated_at: '2026-11-17T00:00:01Z',
  }
}

function entry(fileName: string) {
  return {
    job_id: 3, source: 'pdf', file_name: fileName, imported_at: '2026-12-30T18:05:00Z',
    rows_total: 2, rows_imported: 2, rows_duplicate: 0, rows_error: 0, reconciled: true, can_undo: true,
  }
}

function rowOf(region: HTMLElement, fileName: string): HTMLElement {
  const row = within(region).getByText(fileName).closest('li')
  if (!row) throw new Error(`no row for ${fileName}`)
  return row
}

function statefulImports(initialFailed: ImportJob[]) {
  let failed = initialFailed
  const discarded: number[] = []
  server.use(
    http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [], failed })),
    http.post(`${API}/imports/:id/discard`, ({ params }) => {
      const id = Number(params.id)
      discarded.push(id)
      const job = failed.find((j) => j.id === id)
      if (!job) return HttpResponse.json({ error: 'not found', code: 'IMPORT_JOB_NOT_FOUND' }, { status: 404 })
      failed = failed.filter((j) => j.id !== id)
      return HttpResponse.json({ data: { ...job, discarded_at: '2026-12-30T18:10:00Z' } })
    }),
  )
  return { discarded, remaining: () => failed }
}

describe('ImportTransactionsModal failures (#1255)', () => {
  it('shows Previous imports without a failure block once the file was imported', async () => {
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [entry('statement.pdf')], total: 1, active: [], failed: [] })))
    renderModal()
    const history = await screen.findByRole('region', { name: 'Import history' })
    expect(within(history).getByText('Previous imports')).toBeVisible()
    expect(within(history).getByText('statement.pdf')).toBeVisible()
    expect(screen.queryByRole('heading', { name: 'Could not be read' })).toBeNull()
  })

  it('dismisses one failure at once and keeps the others, also when the window is reopened', async () => {
    const state = statefulImports([failedJob(1, 'first.pdf'), failedJob(2, 'second.pdf')])
    const onDismissed = vi.fn()
    const first = renderModal({ onDismissed })
    const history = await screen.findByRole('region', { name: 'Import history' })
    fireEvent.click(within(rowOf(history, 'first.pdf')).getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(within(history).queryByText('first.pdf')).toBeNull())
    expect(within(history).getByText('second.pdf')).toBeVisible()
    expect(state.discarded).toEqual([1])
    expect(onDismissed).toHaveBeenCalledTimes(1)
    first.unmount()

    renderModal()
    const reopened = await screen.findByRole('region', { name: 'Import history' })
    await waitFor(() => expect(within(reopened).getByText('second.pdf')).toBeVisible())
    expect(within(reopened).queryByText('first.pdf')).toBeNull()
  })

  it('keeps the failure and says so when dismissing fails, then lets the owner press again', async () => {
    let attempts = 0
    let failed = [failedJob(1, 'first.pdf')]
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [], failed })),
      http.post(`${API}/imports/:id/discard`, () => {
        attempts++
        if (attempts === 1) return HttpResponse.json({ error: 'temporary', code: 'INTERNAL' }, { status: 500 })
        failed = []
        return HttpResponse.json({ data: { ...failedJob(1, 'first.pdf'), discarded_at: '2026-12-30T18:10:00Z' } })
      }),
    )
    renderModal()
    const history = await screen.findByRole('region', { name: 'Import history' })
    const row = rowOf(history, 'first.pdf')
    fireEvent.click(within(row).getByRole('button', { name: 'Dismiss' }))
    expect(await within(row).findByRole('alert')).toHaveTextContent('Couldn’t dismiss this. Try again.')
    expect(within(row).getByText('first.pdf')).toBeVisible()
    const again = within(row).getByRole('button', { name: 'Dismiss' })
    expect(again).toBeEnabled()
    fireEvent.click(again)
    await waitFor(() => expect(within(history).queryByText('first.pdf')).toBeNull())
    expect(attempts).toBe(2)
  })

  it('lists a fresh failure with its reason and keeps Try again working', async () => {
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [], failed: [failedJob(1, 'fresh.pdf')] })))
    renderModal()
    const history = await screen.findByRole('region', { name: 'Import history' })
    const row = rowOf(history, 'fresh.pdf')
    expect(within(row).getByText('The statement ended before the total.')).toBeVisible()
    fireEvent.click(within(row).getByRole('button', { name: 'Try again' }))
    expect(screen.getByRole('alert')).toHaveTextContent(/Choose “fresh\.pdf” again/)
    expect(screen.getByRole('button', { name: 'Send & preview' })).toBeVisible()
  })

  it('lists two failed statements once each in the pending list and clears them as each is dismissed', async () => {
    const state = statefulImports([failedJob(1, 'one.pdf'), failedJob(2, 'two.pdf')])
    const onDismissed = vi.fn()
    renderModal({ showList: true, onDismissed })
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getAllByText('one.pdf')).toHaveLength(1)
    expect(within(dialog).getAllByText('two.pdf')).toHaveLength(1)
    const history = within(dialog).getByRole('region', { name: 'Import history' })
    expect(within(history).queryByRole('heading', { name: 'Could not be read' })).toBeNull()

    const firstRow = within(list).getByRole('button', { name: 'one.pdf · Could not be read' }).closest('li')!
    fireEvent.click(within(firstRow).getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(within(list).queryByRole('button', { name: 'one.pdf · Could not be read' })).toBeNull())
    expect(within(list).getByRole('button', { name: 'two.pdf · Could not be read' })).toBeVisible()

    const secondRow = within(list).getByRole('button', { name: 'two.pdf · Could not be read' }).closest('li')!
    fireEvent.click(within(secondRow).getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Pending statements' })).toBeNull())
    expect(screen.getByText('No statements are waiting. Choose files to start a new import.')).toBeVisible()
    expect(screen.queryByText('one.pdf')).toBeNull()
    expect(screen.queryByText('two.pdf')).toBeNull()
    expect(screen.queryByRole('heading', { name: 'Could not be read' })).toBeNull()
    expect(state.discarded).toEqual([1, 2])
    expect(state.remaining()).toEqual([])
    expect(onDismissed).toHaveBeenCalledTimes(2)
  })

  it('keeps a failed pending row and says so when dismissing it fails', async () => {
    let attempts = 0
    server.use(
      http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [], failed: [failedJob(1, 'one.pdf')] })),
      http.post(`${API}/imports/:id/discard`, () => {
        attempts++
        if (attempts === 1) return HttpResponse.error()
        return HttpResponse.json({ data: { ...failedJob(1, 'one.pdf'), discarded_at: '2026-12-30T18:10:00Z' } })
      }),
    )
    renderModal({ showList: true })
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    const row = within(list).getByRole('button', { name: 'one.pdf · Could not be read' }).closest('li')!
    fireEvent.click(within(row).getByRole('button', { name: 'Dismiss' }))
    expect(await within(row).findByRole('alert')).toHaveTextContent('Couldn’t dismiss this. Try again.')
    expect(within(list).getByRole('button', { name: 'one.pdf · Could not be read' })).toBeVisible()
    const again = within(row).getByRole('button', { name: 'Dismiss' })
    expect(again).toBeEnabled()
    fireEvent.click(again)
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Pending statements' })).toBeNull())
    expect(attempts).toBe(2)
  })

  it('shows an active statement together with a failure only once in the list', async () => {
    server.use(http.get(`${API}/imports`, () => HttpResponse.json({ data: [], total: 0, active: [activeJob(9, 'waiting.pdf')], failed: [failedJob(1, 'fresh.pdf')] })))
    renderModal()
    const list = await screen.findByRole('region', { name: 'Pending statements' })
    const dialog = screen.getByRole('dialog')
    expect(within(list).getByRole('button', { name: 'waiting.pdf · Ready' })).toBeVisible()
    expect(within(list).getByRole('button', { name: 'fresh.pdf · Could not be read' })).toBeVisible()
    expect(within(dialog).getAllByText('fresh.pdf')).toHaveLength(1)
    const history = within(dialog).getByRole('region', { name: 'Import history' })
    expect(within(history).queryByText('fresh.pdf')).toBeNull()
  })
})
