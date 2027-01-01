import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router-dom'
import { csvImports } from '../test/csvImports'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'
import * as fx from '../test/fixtures'
import { ImportTransactionsModal } from './ImportTransactionsModal'
import { PreviewSummary } from './import/PreviewSummary'
import type { ImportJob, ImportResult } from '../types/transaction'

beforeEach(() => { resetStores() })

const API = '/api/v1'

const brokerageHeaders = ['Trade Dt', 'Action', 'Symbol', 'Quantity', 'Price', 'Security Description', 'Net Cash']
const brokerageSamples = [
  { line: 4, values: ['12/15/2026', 'Buy', 'ABC', '2', '40', 'Buy Example, Inc.', '-81.00'] },
  { line: 5, values: ['12/17/2026', 'Sell', 'ABC', '-1', '44', 'Sell Example', '43.00'] },
]
const brokerageMapping = {
  date: 'Trade Dt', date_format: 'MM/DD/YYYY', amount: 'Net Cash', debit: '', credit: '',
  description: 'Security Description', activity: 'Action', symbol: 'Symbol', quantity: 'Quantity', balance: '',
}

function previewData(overrides: Record<string, unknown> = {}) {
  return {
    source: 'csv', version: 'preview-v1',
    mapping: brokerageMapping,
    headers: brokerageHeaders,
    samples: brokerageSamples,
    total_rows: 2, new_count: 2, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
    rows: [
      { line: 4, date: '2026-12-15T00:00:00Z', amount: '-81', cash: '-81', description: 'Buy Example, Inc.', symbol: 'ABC', activity: 'buy', status: 'new', confidence: 1, needs_review: false },
      { line: 5, date: '2026-12-17T00:00:00Z', amount: '43', cash: '43', description: 'Sell Example', symbol: 'ABC', activity: 'sell', status: 'new', confidence: 1, needs_review: false },
    ],
    ...overrides,
  }
}

// openColumns is the answer for a file whose columns the owner has to choose.
function openColumns(overrides: Record<string, unknown> = {}) {
  return { columns: { headers: brokerageHeaders, missing: ['date', 'amount', 'description'], samples: brokerageSamples, ...overrides } }
}

function renderModal() {
  return render(
    <MemoryRouter>
      <ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} onClose={vi.fn()} onImported={vi.fn()} />
    </MemoryRouter>,
  )
}

function pickFile(container: HTMLElement, body = 'Trade Dt,Action\n', name = 'brokerage.csv') {
  fireEvent.change(container.querySelector('input[type="file"]')!, {
    target: { files: [new File([body], name, { type: 'text/csv' })] },
  })
}

describe('CSV column mapping with AI help and sample rows (#1175)', () => {
  it('discloses the AI fallback before Preview, sends nothing on file choice, and opens the normal preview after one click', async () => {
    const seen = csvImports(() => ({ preview: previewData() }))
    const { container } = renderModal()
    pickFile(container)
    // Choosing a file sends nothing and offers the disclosure before any click.
    expect(seen).toHaveLength(0)
    const disclosure = await screen.findByRole('region', { name: /column help/i })
    expect(disclosure).toHaveTextContent(/If needed, Preview sends the headers and every redacted line/i)
    expect(disclosure).toHaveTextContent(/to identify columns, activities, asset types and renamed securities/i)
    expect(disclosure).toHaveTextContent(/account numbers, card numbers or contact details are left out/i)
    expect(disclosure).not.toHaveTextContent(/first 2 data rows/i)
    expect(disclosure).toHaveTextContent(/OpenAI primary/)
    expect(disclosure).toHaveTextContent(/gpt-6-luna/)
    expect(disclosure).toHaveTextContent(/api\.openai\.com/)
    expect(disclosure).toHaveTextContent(/Clicking Preview is your consent for this file/i)
    expect(disclosure).toHaveTextContent(/Nothing is posted to your ledger/i)

    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(seen).toHaveLength(1))
    expect(seen[0]).toEqual({ step: 'read', consent: true, config_version: 'v1', review: {} })
    // The mapped file shows the ordinary preview directly, with no mapper step.
    expect(await screen.findByText('2 new')).toBeInTheDocument()
    expect(screen.queryByText('Map your columns')).not.toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Rows from your file' })).not.toBeInTheDocument()
  })

  it('keeps a local-only path that never asks AI and shows two aligned sample rows for manual mapping', async () => {
    const seen = csvImports(({ step, columns }) => step === 'read' && !columns ? openColumns() : { preview: previewData() })
    const { container } = renderModal()
    pickFile(container)
    fireEvent.click(await screen.findByRole('button', { name: 'Preview without AI' }))
    expect(await screen.findByText('Map your columns')).toBeInTheDocument()
    await waitFor(() => expect(seen).toHaveLength(1))
    expect(seen[0]).toEqual({ step: 'read', consent: false, review: {} })

    const table = screen.getByRole('region', { name: 'Rows from your file' })
    expect(table).toHaveClass('overflow-x-auto')
    const columnHeaders = within(table).getAllByRole('columnheader').map((h) => h.textContent)
    expect(columnHeaders).toEqual(['Column', 'Line 4', 'Line 5'])
    const tradeDt = within(table).getByRole('rowheader', { name: 'Trade Dt' }).closest('tr')!
    expect(within(tradeDt).getByText('12/15/2026')).toBeVisible()
    expect(within(tradeDt).getByText('12/17/2026')).toBeVisible()
    const description = within(table).getByRole('rowheader', { name: 'Security Description' }).closest('tr')!
    expect(within(description).getByText('Buy Example, Inc.')).toBeVisible()
    expect(within(description).getByText('Sell Example')).toBeVisible()
    const netCash = within(table).getByRole('rowheader', { name: 'Net Cash' }).closest('tr')!
    expect(within(netCash).getByText('-81.00')).toBeVisible()
    expect(within(netCash).getByText('43.00')).toBeVisible()

    // Choosing columns keeps the sample rows in view for comparison.
    fireEvent.change(screen.getByLabelText('Date'), { target: { value: 'Trade Dt' } })
    fireEvent.change(screen.getByLabelText('How dates are written (optional)'), { target: { value: 'MM/DD/YYYY' } })
    fireEvent.change(screen.getByLabelText('Amount'), { target: { value: 'Net Cash' } })
    fireEvent.change(screen.getByLabelText('Description'), { target: { value: 'Security Description' } })
    fireEvent.change(screen.getByLabelText('Activity (optional)'), { target: { value: 'Action' } })
    fireEvent.change(screen.getByLabelText('Symbol (optional)'), { target: { value: 'Symbol' } })
    fireEvent.change(screen.getByLabelText('Quantity (optional)'), { target: { value: 'Quantity' } })
    expect(screen.getByRole('region', { name: 'Rows from your file' })).toBeVisible()
    expect(within(table).getByText('Buy Example, Inc.')).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Preview without AI' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toEqual({ step: 'read', consent: false, review: {}, columns: {
      date: 'Trade Dt', date_format: 'MM/DD/YYYY', amount: 'Net Cash',
      description: 'Security Description', activity: 'Action', symbol: 'Symbol', quantity: 'Quantity',
    } })
    expect(await screen.findByText('2 new')).toBeInTheDocument()
    // The locally mapped preview uses each trade's signed cash for the totals.
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $43.00 (1) · Money out $81.00 (1)')
    expect(screen.queryByText('Map your columns')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Import 2 new' }))
    await waitFor(() => expect(seen).toHaveLength(3))
    expect(seen[2]).toEqual({ step: 'import', review: { version: 'preview-v1' } })
  })

  it('shows one numbered row when there is one record, and keeps quoted commas, newlines, empty cells and long text intact', async () => {
    const longText = 'Coffee, tea and a very long description that stays visible in full for the person mapping this file'
    const oneRow = [{ line: 1, values: ['2026-12-01', '-4.50', 'Coffee'] }]
    csvImports(() => openColumns({ headers: ['Column 1', 'Column 2', 'Column 3'], samples: oneRow }))
    const { container, unmount } = renderModal()
    pickFile(container)
    fireEvent.click(await screen.findByRole('button', { name: 'Preview without AI' }))
    await screen.findByText('Match the numbered columns from left to right in your file, then preview the first transaction.')
    let table = screen.getByRole('region', { name: 'Rows from your file' })
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Column', 'Line 1'])
    expect(within(table).queryByRole('columnheader', { name: 'Line 2' })).not.toBeInTheDocument()
    expect(within(table).getByRole('rowheader', { name: 'Column 1' }).closest('tr')).toHaveTextContent('2026-12-01')
    unmount()

    const quotedSamples = [
      { line: 4, values: ['2026-12-01', `Line one\n${longText}`, '4.50', ''] },
      { line: 5, values: ['2026-12-02', '', '', '20.00'] },
    ]
    csvImports(() => openColumns({ headers: ['When', 'Memo', 'Out', 'In'], samples: quotedSamples }))
    const second = renderModal()
    pickFile(second.container, 'When,Memo,Out,In\n', 'bank.csv')
    fireEvent.click(await screen.findByRole('button', { name: 'Preview without AI' }))
    table = await screen.findByRole('region', { name: 'Rows from your file' })
    const memo = within(table).getByRole('rowheader', { name: 'Memo' }).closest('tr')!
    expect(within(memo).getByText(new RegExp('Line one'))).toHaveTextContent(longText)
    const out = within(table).getByRole('rowheader', { name: 'Out' }).closest('tr')!
    const outCells = within(out).getAllByRole('cell')
    expect(outCells[0].textContent).toBe('4.50')
    expect(outCells[1].textContent).toBe('')
    const inRow = within(table).getByRole('rowheader', { name: 'In' }).closest('tr')!
    const inCells = within(inRow).getAllByRole('cell')
    expect(inCells[0].textContent).toBe('')
    expect(inCells[1].textContent).toBe('20.00')
  })

  it('prefills only the trusted part of an uncertain AI suggestion and asks for the rest', async () => {
    const seen = csvImports(({ columns }) => columns ? { preview: previewData() } : openColumns({
      missing: ['amount'], asked_ai: true,
      mapping: {
        date: 'Trade Dt', date_format: 'MM/DD/YYYY', description: 'Security Description',
        activity: 'Action', symbol: 'Symbol', quantity: 'Quantity', amount: '', debit: '', credit: '', balance: '',
      },
    }))
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/Clicking Preview is your consent/)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('Map your columns')).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent(/wasn.t sure about every column|choose the remaining columns/i)
    expect(screen.getByLabelText('Date')).toHaveValue('Trade Dt')
    expect(screen.getByLabelText('How dates are written (optional)')).toHaveValue('MM/DD/YYYY')
    expect(screen.getByLabelText('Description')).toHaveValue('Security Description')
    expect(screen.getByLabelText('Activity (optional)')).toHaveValue('Action')
    expect(screen.getByLabelText('Symbol (optional)')).toHaveValue('Symbol')
    expect(screen.getByLabelText('Quantity (optional)')).toHaveValue('Quantity')
    expect(screen.getByLabelText('Amount')).toHaveValue('')
    expect(screen.getByRole('region', { name: 'Rows from your file' })).toBeVisible()

    fireEvent.change(screen.getByLabelText('Amount'), { target: { value: 'Net Cash' } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toMatchObject({ step: 'read', consent: true, config_version: 'v1', columns: { date: 'Trade Dt', date_format: 'MM/DD/YYYY', amount: 'Net Cash', activity: 'Action' } })
    expect(await screen.findByText('2 new')).toBeInTheDocument()
  })

  it('falls back to the manual mapper with samples when AI is unavailable or not configured', async () => {
    const seen = csvImports(() => openColumns({ asked_ai: true, ai_failure: 'The AI service did not answer in time.' }))
    const { container, unmount } = renderModal()
    pickFile(container)
    await screen.findByText(/Clicking Preview is your consent/)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('Map your columns')).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent('AI didn’t name the columns. The AI service did not answer in time. Choose them below using the rows from your file.')
    expect(screen.getByRole('region', { name: 'Rows from your file' })).toBeVisible()
    expect(seen).toHaveLength(1)
    unmount()

    // No extraction target: Preview stays local and still gives sample rows on failure.
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({
        data: {
          ...fx.globalAISettings,
          use_cases: fx.globalAISettings.use_cases.map((u) => u.key === 'statement_extraction' ? { ...u, enabled: false } : u),
        },
      })),
    )
    const local = csvImports(() => openColumns())
    const second = renderModal()
    pickFile(second.container)
    const notice = await screen.findByRole('region', { name: /column help/i })
    expect(notice).toHaveTextContent(/on the Offbook server/i)
    expect(notice).toHaveTextContent(/AI column help isn.t connected|without AI/i)
    expect(screen.queryByRole('button', { name: 'Preview without AI' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('Map your columns')).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Rows from your file' })).toBeVisible()
    expect(local).toEqual([{ step: 'read', consent: false, review: {} }])
  })

  it('lets the user edit columns after an AI-mapped preview and read the file again', async () => {
    const seen = csvImports(() => ({ preview: previewData() }))
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/Clicking Preview is your consent/)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('2 new')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Edit columns' }))
    expect(screen.getByText('Map your columns')).toBeInTheDocument()
    expect(screen.getByLabelText('Date')).toHaveValue('Trade Dt')
    expect(screen.getByLabelText('How dates are written (optional)')).toHaveValue('MM/DD/YYYY')
    expect(screen.getByLabelText('Amount')).toHaveValue('Net Cash')
    expect(screen.getByRole('region', { name: 'Rows from your file' })).toBeVisible()
    // Nothing changed yet, so the preview is still the one to import.
    expect(screen.getByRole('button', { name: 'Import 2 new' })).toBeEnabled()

    fireEvent.change(screen.getByLabelText('Activity (optional)'), { target: { value: '' } })
    expect(screen.queryByRole('button', { name: /^Import/ })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toMatchObject({ step: 'read', columns: { date: 'Trade Dt', amount: 'Net Cash', description: 'Security Description' } })
    expect(seen[1].columns).not.toHaveProperty('activity')
  })

  it('keeps the columns still while the file is read, and goes on in this window when one was closed', async () => {
    let release = () => {}
    const held = new Promise<void>((resolve) => { release = resolve })
    const seen = csvImports(async () => {
      await held
      return { preview: previewData() }
    })
    const waiting = {
      id: 60, account_id: fx.account1.id, status: 'extracted', phase: 'columns', source: 'csv', file_name: 'brokerage.csv', dispatch_state: 'received',
      rows_total: 0, created_at: '', updated_at: '', ...openColumns({ missing: ['amount'], asked_ai: true, mapping: { ...brokerageMapping, amount: '' } }),
    } as unknown as ImportJob
    render(<ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} initialJob={waiting} onClose={vi.fn()} onImported={vi.fn()} />)
    // The server has the file, so it is not asked for again.
    expect(screen.getByRole('alert')).toHaveTextContent(/choose the remaining columns/)
    expect(screen.getByLabelText('Date')).toHaveValue('Trade Dt')
    await screen.findByText(/Clicking Preview is your consent/)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Map the date, amount and description columns first.')
    expect(seen).toHaveLength(0)

    fireEvent.change(screen.getByLabelText('Amount'), { target: { value: 'Net Cash' } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(seen).toHaveLength(1))
    expect(seen[0].columns).toMatchObject({ date: 'Trade Dt', amount: 'Net Cash' })
    expect(screen.getByLabelText('Amount')).toBeDisabled()
    release()
    expect(await screen.findByRole('button', { name: 'Import 2 new' })).toBeEnabled()
  })

  it('shows how far a long CSV is, and then its preview', async () => {
    const reading = { id: 61, account_id: fx.account1.id, status: 'processing', phase: 'extracting', source: 'csv', file_name: 'long.csv', dispatch_state: 'may_have_sent', rows_total: 0, created_at: '', updated_at: '' }
    let done = false
    server.use(
      http.post(`${API}/imports`, () => HttpResponse.json({ data: reading }, { status: 202 })),
      http.get(`${API}/imports/61`, () => HttpResponse.json({ data: done
        ? { ...reading, status: 'extracted', phase: 'preview', preview: previewData() }
        : { ...reading, statement: { processed_pages: 120, page_count: 300 } } })),
    )
    const { container } = renderModal()
    pickFile(container, 'Date\n', 'long.csv')
    await screen.findByText(/Clicking Preview is your consent/)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText(/Reading “long.csv” · 120 of 300 lines… You can close this window/)).toBeVisible()
    done = true
    expect(await screen.findByRole('button', { name: 'Import 2 new' }, { timeout: 4000 })).toBeEnabled()
  })

  it('asks for the file again when a reading failed in another window', async () => {
    const failed = {
      id: 60, account_id: fx.account1.id, status: 'failed', phase: 'failed', source: 'csv', file_name: 'bank.csv', dispatch_state: 'not_sent',
      rows_total: 0, created_at: '', updated_at: '', error_code: 'no_rows', error_message: 'This file has no transactions in it.',
    } as unknown as ImportJob
    render(<ImportTransactionsModal accounts={fx.accounts} initialAccountID={fx.account1.id} initialJob={failed} onClose={vi.fn()} onImported={vi.fn()} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Choose “bank.csv” again to read it.')
    expect(screen.getByRole('button', { name: 'Preview' })).toBeDisabled()
  })

  it('asks before it reads a file that was imported already', async () => {
    const seen: (string | null)[] = []
    server.use(http.post(`${API}/imports`, async ({ request }) => {
      const form = await request.formData()
      seen.push(`${form.get('consent')} ${form.get('allow_duplicate')}`)
      return form.get('allow_duplicate') === 'true'
        ? HttpResponse.json({ data: { id: 62, status: 'extracted', phase: 'preview', source: 'csv', dispatch_state: 'not_sent', preview: previewData() } }, { status: 202 })
        : HttpResponse.json({ error: 'dup', code: 'DUPLICATE_STATEMENT', prior: { job_id: 1 } }, { status: 409 })
    }))
    const { container } = renderModal()
    pickFile(container)
    fireEvent.click(await screen.findByRole('button', { name: 'Preview without AI' }))
    expect(await screen.findByText(/already imported this exact file/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Read again', hidden: true }))
    expect(await screen.findByRole('button', { name: 'Import 2 new' })).toBeEnabled()
    // Reading it again keeps to the choice not to ask AI.
    expect(seen).toEqual(['false null', 'false true'])
  })

  it('offers AI for a file that was read without it, and again when AI did not answer', async () => {
    const seen = csvImports(({ step, consent }) => ({ preview: previewData(step === 'read' && consent && seen.length === 2 ? { ai_failed: 'all', ai_failure: 'The AI service did not answer in time.' } : { asset_types: [{ symbol: 'ABC', kind: 'fund' }] }) }))
    const { container } = renderModal()
    pickFile(container)
    fireEvent.click(await screen.findByRole('button', { name: 'Preview without AI' }))
    fireEvent.change(await screen.findByLabelText('Asset type for ABC'), { target: { value: 'equity' } })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Import 2 new' })).toBeEnabled())
    expect(screen.getByText('Sends the redacted lines to OpenAI primary.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Read with AI', hidden: true }))
    await waitFor(() => expect(seen.map((s) => s.step)).toEqual(expect.arrayContaining(['read', 'preview', 'read'])))
    // What the owner decided is previewed again on the new reading.
    await waitFor(() => expect(seen.at(-1)).toEqual({ step: 'preview', review: { asset_kinds: { ABC: 'equity' } } }))
    expect(seen.filter((s) => s.step === 'read').at(-1)).toEqual({ step: 'read', consent: true, config_version: 'v1', review: {} })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Import 2 new' })).toBeEnabled())
    expect(screen.queryByRole('button', { name: 'Read with AI', hidden: true })).not.toBeInTheDocument()
  })

  it('lets the owner choose an unresolved activity inline, change it, re-preview and save without AI', async () => {
    const resolvedPreview = (activity: string, version: string) => previewData({
      version,
      new_count: 2, error_count: 0, ai_failed: 'part', ai_failure: 'It left out 1 line.',
      rows: [
        { line: 2, date: '2026-11-23T00:00:00Z', amount: '0.5', cash: '-20', description: 'Dividend reinvestment', symbol: 'ABC', activity, status: 'new', confidence: 1, needs_review: false },
        { line: 3, date: '2026-11-23T00:00:00Z', amount: '5', description: 'Cash dividend', symbol: '', activity: 'dividend', status: 'new', confidence: 1, needs_review: false },
      ],
    })
    const unresolved = previewData({
      version: 'pending-v1', new_count: 1, error_count: 1, ai_failed: 'part', ai_failure: 'It left out 1 line.',
      rows: [
        { line: 2, date: '2026-11-23T00:00:00Z', amount: '0.5', original_amount: '-20', description: 'Dividend reinvestment', symbol: 'ABC', activity: '', status: 'error', error: 'The file does not say what moved these units', needs_activity: true, confidence: 1, needs_review: false },
        { line: 3, date: '2026-11-23T00:00:00Z', amount: '5', description: 'Cash dividend', symbol: '', activity: 'dividend', status: 'new', confidence: 1, needs_review: false },
      ],
    })
    const seen = csvImports(({ step, review }) => {
      const activity = review.activities?.[2] ?? 'buy'
      return { preview: step === 'read' ? unresolved : resolvedPreview(activity, `preview-${activity}`) }
    })
    const { container } = renderModal()
    pickFile(container, 'Activity,Quantity\n', 'semantics.csv')
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('1 waiting for you')).toBeInTheDocument()
    expect(screen.getByText(/1 thing to decide below/)).toBeVisible()
    // Pending and new cash rows follow the preview's own signed amounts.
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $5.00 (1) · Money out $0.00 (0)')
    // The pending row keeps its original description and printed values so the
    // owner can judge the activity without opening the CSV again.
    const pendingRow = screen.getByText('Dividend reinvestment').closest('tr')!
    expect(pendingRow).toHaveTextContent('0.5 ABC')
    expect(pendingRow).toHaveTextContent('−$20.00')
    expect(pendingRow).toHaveTextContent(/choose the activity/i)
    expect(pendingRow).toHaveTextContent('The file does not say what moved these units.')
    expect(screen.getByText(/AI didn’t answer for part of this file/)).toBeVisible()
    const select = screen.getByLabelText('Activity for line 2') as HTMLSelectElement
    expect(select).toHaveValue('')
    expect(screen.getByLabelText('Activity for line 2')).toBeVisible()
    expect(screen.queryByLabelText('Activity for line 3')).not.toBeInTheDocument()

    fireEvent.change(select, { target: { value: 'buy' } })
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toEqual({ step: 'preview', review: { activities: { 2: 'buy' } } })
    expect(await screen.findByText('2 new')).toBeInTheDocument()
    // The next preview does not ask AI, but the notice stays true.
    expect(screen.getByText(/AI didn’t answer for part of this file/)).toBeVisible()
    // The new trade's signed cash is counted once next to the cash dividend.
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $5.00 (1) · Money out $20.00 (1)')

    // The chosen row stays editable; changing it re-previews only that choice.
    const editable = screen.getByLabelText('Activity for line 2') as HTMLSelectElement
    expect(editable).toHaveValue('buy')
    fireEvent.change(editable, { target: { value: 'sell' } })
    await waitFor(() => expect(seen).toHaveLength(3))
    expect(seen[2].review).toEqual({ activities: { 2: 'sell' } })
    expect(screen.getByLabelText('Activity for line 2')).toHaveValue('sell')
    expect(screen.getByText('2 new')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Import 2 new' }))
    await waitFor(() => expect(seen).toHaveLength(4))
    expect(seen[3]).toEqual({ step: 'import', review: { activities: { 2: 'sell' }, version: 'preview-sell' } })
  })

  it('keeps what the owner decided through flip signs, asset type choice and import without a second AI call', async () => {
    const aiRows = [
      { line: 4, date: '2026-11-23T00:00:00Z', amount: '0.375', cash: '-30', description: 'Dividend reinvestment', symbol: 'ABC', activity: 'buy', status: 'new', activity_from_ai: true, confidence: 1, needs_review: false },
      { line: 5, date: '2026-11-23T00:00:00Z', amount: '30.08', description: 'Dividend', symbol: '', activity: 'dividend', status: 'new', confidence: 1, needs_review: false },
    ]
    const seen = csvImports(({ review }) => {
      const kind = review.asset_kinds?.ABC
      return { preview: previewData({
        version: kind ? `preview-${kind}` : review.flip_signs ? 'preview-flipped' : 'preview-v1',
        mapping: { ...brokerageMapping, flip_sign: !!review.flip_signs },
        rows: aiRows,
        asset_types: [{ symbol: 'ABC', ...(kind ? { kind } : {}) }],
      }) }
    })
    const { container } = renderModal()
    pickFile(container, 'Activity,Quantity\n', 'semantics.csv')
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await screen.findByText('2 new')
    expect(seen[0]).toMatchObject({ step: 'read', consent: true })
    // The AI-decided activity is applied and shown as text, and can be changed.
    expect(screen.queryByLabelText('Activity for line 4')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Change activity for line 4' })).toBeVisible()
    expect(screen.queryByLabelText('Activity for line 5')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('checkbox', { name: 'Flip signs' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toEqual({ step: 'preview', review: { flip_signs: true } })

    fireEvent.change(screen.getByLabelText('Asset type for ABC'), { target: { value: 'fund' } })
    await waitFor(() => expect(seen).toHaveLength(3))
    expect(seen[2]).toEqual({ step: 'preview', review: { flip_signs: true, asset_kinds: { ABC: 'fund' } } })

    fireEvent.click(screen.getByRole('button', { name: 'Import 2 new' }))
    await waitFor(() => expect(seen).toHaveLength(4))
    expect(seen[3]).toEqual({ step: 'import', review: { flip_signs: true, asset_kinds: { ABC: 'fund' }, version: 'preview-fund' } })
  })

  it('keeps activity decisions visible and editable beyond the first 12 preview rows', async () => {
    const aiRows = Array.from({ length: 14 }, (_, i) => {
      const line = i + 2
      return {
        line, date: '2026-11-23T00:00:00Z', amount: `${line}`, description: `Row ${line}`,
        symbol: '', activity: line === 15 ? 'buy' : 'dividend', status: 'new',
        ...(line === 15 ? { activity_from_ai: true } : {}),
        confidence: 1, needs_review: false,
      }
    })
    const unresolved = [
      ...aiRows.slice(0, 12),
      {
        line: 16, date: '2026-11-23T00:00:00Z', amount: '0.5', original_amount: '-20',
        description: 'Row 16 reinvestment', symbol: 'ABC', activity: '', status: 'error',
        error: 'The file does not say what moved these units',
        needs_activity: true, confidence: 1, needs_review: false,
      },
    ]
    const seen = csvImports(({ review }) => ({ preview: review.activities?.[16]
      ? previewData({ version: 'resolved-v1', total_rows: 15, new_count: 15, rows: [...aiRows, { ...unresolved[12], status: 'new', error: undefined, activity: 'buy', needs_activity: false }] })
      : previewData({ version: 'pending-v1', total_rows: 15, new_count: 13, error_count: 1, rows: [...aiRows, ...unresolved.slice(12)] }) }))
    const { container } = renderModal()
    pickFile(container, 'Activity,Quantity\n', 'long.csv')
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await screen.findByText('1 waiting for you')
    // Row 16 is past the first 12 but pending, so it comes first. The rest,
    // with what AI decided, opens on request.
    expect(screen.queryByText('Row 15')).not.toBeInTheDocument()
    expect(screen.getByLabelText('Activity for line 16')).toHaveValue('')
    expect(screen.getByText(/Showing 12 of 15 rows\./)).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Activity for line 16'), { target: { value: 'buy' } })
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1].review).toEqual({ activities: { 16: 'buy' } })
    await screen.findByText('15 new')
    // The row just answered keeps its field.
    expect(screen.getByLabelText('Activity for line 16')).toHaveValue('buy')
    expect(screen.getByText(/Showing 13 of 15 rows\./)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show all' }))
    fireEvent.click(screen.getByRole('button', { name: 'Change activity for line 15' }))
    expect(screen.getByLabelText('Activity for line 15')).toHaveValue('buy')
    expect(screen.queryByText(/Showing/)).not.toBeInTheDocument()
  })

  it('drops the activities the owner chose when the columns change, and keeps the rest', async () => {
    const line = { line: 4, date: '2026-11-23T00:00:00Z', amount: '0.375', cash: '-30', description: 'Dividend reinvestment', symbol: 'ABC', activity: 'buy', status: 'new', confidence: 1, needs_review: false }
    const seen = csvImports(({ review }) => ({ preview: previewData({
      rows: [{ ...line, activity: review.activities?.[4] ?? 'buy' }], asset_types: [{ symbol: 'ABC', kind: review.asset_kinds?.ABC }],
    }) }))
    const { container } = renderModal()
    pickFile(container, 'Activity,Quantity\n', 'semantics.csv')
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Change activity for line 4' }))
    fireEvent.change(screen.getByLabelText('Activity for line 4'), { target: { value: 'sell' } })
    await waitFor(() => expect(screen.getByLabelText('Activity for line 4')).toHaveValue('sell'))
    fireEvent.change(screen.getByLabelText('Asset type for ABC'), { target: { value: 'fund' } })
    await waitFor(() => expect(seen.at(-1)?.review).toEqual({ activities: { 4: 'sell' }, asset_kinds: { ABC: 'fund' } }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Edit columns' })).toBeEnabled())

    fireEvent.click(screen.getByRole('button', { name: 'Edit columns' }))
    fireEvent.change(screen.getByLabelText('Activity (optional)'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(seen).toHaveLength(5))
    expect(seen[3].columns).not.toHaveProperty('activity')
    expect(seen[4]).toEqual({ step: 'preview', review: { asset_kinds: { ABC: 'fund' } } })
  })

  it('keeps that a column has no signs until the owner takes another amount column', async () => {
    const rows = [
      { line: 4, date: '2026-12-15T00:00:00Z', amount: '-1', description: 'Upkeep', activity: 'fee', activity_from_ai: true, status: 'new', confidence: 1, needs_review: false },
      { line: 5, date: '2026-12-17T00:00:00Z', amount: '5', description: 'Correction', status: 'error', needs_activity: true, error: 'This file prints money without a sign', confidence: 1, needs_review: false },
    ]
    let unsigned = true
    const seen = csvImports(({ columns }) => {
      if (columns) unsigned = columns.unsigned === true
      return { preview: previewData({ rows, new_count: 1, error_count: 1, mapping: { ...brokerageMapping, unsigned } }) }
    })
    const columns = () => seen.flatMap((step) => step.columns ?? [])
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    // Green would say that the money came in.
    expect(await screen.findByText('$5.00')).not.toHaveClass('text-gain')

    await waitFor(() => expect(screen.getByRole('button', { name: 'Edit columns' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Edit columns' }))
    fireEvent.change(screen.getByLabelText('Activity (optional)'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(columns()).toHaveLength(1))
    expect(columns()[0]).toMatchObject({ unsigned: true, amount: 'Net Cash' })

    await waitFor(() => expect(screen.getByRole('button', { name: 'Edit columns' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Edit columns' }))
    fireEvent.change(screen.getByLabelText('Amount'), { target: { value: 'Price' } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(columns()).toHaveLength(2))
    expect(columns()[1]).toMatchObject({ amount: 'Price' })
    expect(columns()[1]).not.toHaveProperty('unsigned')
  })

  it('clears the old sample rows and chooser when another file is chosen', async () => {
    csvImports(() => openColumns())
    const { container } = renderModal()
    pickFile(container)
    fireEvent.click(await screen.findByRole('button', { name: 'Preview without AI' }))
    expect(await screen.findByRole('region', { name: 'Rows from your file' })).toBeVisible()
    pickFile(container, 'When,What,How much\n', 'other.csv')
    expect(screen.queryByText('Map your columns')).not.toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Rows from your file' })).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })
})

describe('CSV new symbol asset type confirmation', () => {
  const tradeRows = [
    { line: 4, date: '2026-12-15T00:00:00Z', amount: '2', cash: '-81', description: 'Buy Example, Inc.', symbol: 'ABC', activity: 'buy', status: 'new', confidence: 1, needs_review: false },
    { line: 5, date: '2026-12-17T00:00:00Z', amount: '-1', cash: '43', description: 'Sell Example', symbol: 'ABC', activity: 'sell', status: 'new', confidence: 1, needs_review: false },
  ]
  const pending = previewData({ rows: tradeRows, asset_types: [{ symbol: 'ABC' }] })

  it('keeps both trades visible, asks for the asset type once, re-previews and saves with the same choice and no second AI call', async () => {
    const seen = csvImports(({ review }) => {
      const kind = review.asset_kinds?.ABC
      return { preview: kind ? previewData({ version: `preview-${kind}`, rows: tradeRows, asset_types: [{ symbol: 'ABC', kind }] }) : pending }
    })
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/Clicking Preview is your consent/)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))

    const chooser = await screen.findByRole('region', { name: 'Asset type for new symbols' })
    expect(chooser).toHaveTextContent('ABC')
    const select = within(chooser).getByLabelText('Asset type for ABC') as HTMLSelectElement
    expect(select).toHaveValue('')
    expect(within(chooser).getByRole('option', { name: 'Stocks' })).toBeInTheDocument()
    expect(within(chooser).queryByRole('option', { name: 'Cash' })).not.toBeInTheDocument()
    // Both rows and their units and cash stay visible before the type is chosen.
    expect(screen.getByText('2 new')).toBeInTheDocument()
    const buyRow = screen.getByText('Buy Example, Inc.').closest('tr')!
    expect(buyRow).toHaveTextContent('2 ABC')
    expect(buyRow).toHaveTextContent('−$81.00')
    const sellRow = screen.getByText('Sell Example').closest('tr')!
    expect(sellRow).toHaveTextContent('−1 ABC')
    expect(sellRow).toHaveTextContent('$43.00')
    expect(screen.getByRole('button', { name: 'Import 2 new' })).toBeDisabled()

    fireEvent.change(select, { target: { value: 'equity' } })
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toEqual({ step: 'preview', review: { asset_kinds: { ABC: 'equity' } } })
    await waitFor(() => expect(within(screen.getByRole('region', { name: 'Asset type for new symbols' })).getByLabelText('Asset type for ABC')).toHaveValue('equity'))
    expect(screen.getByRole('button', { name: 'Import 2 new' })).toBeEnabled()

    // Changing the choice previews again with the new type only.
    fireEvent.change(screen.getByLabelText('Asset type for ABC'), { target: { value: 'crypto' } })
    await waitFor(() => expect(seen).toHaveLength(3))
    expect(seen[2].review).toEqual({ asset_kinds: { ABC: 'crypto' } })
    await waitFor(() => expect(screen.getByLabelText('Asset type for ABC')).toHaveValue('crypto'))
    expect(screen.getByRole('button', { name: 'Import 2 new' })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: 'Import 2 new' }))
    await waitFor(() => expect(seen).toHaveLength(4))
    expect(seen[3]).toEqual({ step: 'import', review: { asset_kinds: { ABC: 'crypto' }, version: 'preview-crypto' } })
  })

  it('drops the pending asset choice when another file is selected', async () => {
    csvImports(() => ({ preview: pending }))
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/Clicking Preview is your consent/)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByRole('region', { name: 'Asset type for new symbols' })).toBeVisible()
    pickFile(container, 'Date,Description,Amount\n', 'other.csv')
    expect(screen.queryByRole('region', { name: 'Asset type for new symbols' })).not.toBeInTheDocument()
    expect(screen.queryByText('2 new')).not.toBeInTheDocument()
  })
})

describe('CSV notice stays one sentence with expandable details (batch 4)', () => {
  it('shows one sentence with model, host and notes in a closed disclosure, and returns to the PDF notice for a PDF', async () => {
    const { container } = renderModal()
    // Before choosing a file, the File hint still covers CSV, PDF and photos.
    expect(await screen.findByText(/A CSV can list transactions or holdings/)).toBeInTheDocument()
    pickFile(container)

    const notice = await screen.findByRole('region', { name: /column help/i })
    const sentence = within(notice).getByText(/If needed, Preview sends the headers and every redacted line/i)
    expect(sentence).toHaveTextContent('If needed, Preview sends the headers and every redacted line of this file to OpenAI primary to identify columns, activities, asset types and renamed securities.')
    // Model, host and notes are folded away behind the disclosure summary.
    const details = notice.querySelector('details')!
    expect(details).not.toHaveAttribute('open')
    const summary = within(notice).getByText('Model, host and privacy notes')
    expect(summary.tagName).toBe('SUMMARY')
    expect(details).toHaveTextContent('gpt-6-luna')
    expect(details).toHaveTextContent('api.openai.com')
    expect(details).toHaveTextContent(/account numbers, card numbers or contact details are left out/i)
    expect(details).toHaveTextContent(/Clicking Preview is your consent for this file/i)
    expect(details).toHaveTextContent(/nothing is posted to your ledger/i)
    expect(details).toHaveTextContent(/Use Preview without AI to keep the file from going to AI/i)
    // With a CSV chosen no PDF or photo wording remains anywhere in the modal.
    expect(screen.queryByText(/PDF|photo/i)).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Preview without AI' })).toBeInTheDocument()

    // Choosing a PDF brings back its own destination notice and File hint.
    fireEvent.change(container.querySelector('input[type="file"]')!, {
      target: { files: [new File(['%PDF-1.4'], 'statement.pdf', { type: 'application/pdf' })] },
    })
    expect(await screen.findByRole('region', { name: 'Destination and document scope' })).toHaveTextContent(/original PDF will be sent to api\.openai\.com/i)
    expect(screen.getByText('PDF and photos leave this app only after your explicit click below.')).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: /column help/i })).not.toBeInTheDocument()

    // Choosing another CSV restores the single sentence, collapsed again.
    pickFile(container, 'Date,Description,Amount\n', 'bank.csv')
    const csvAgain = await screen.findByRole('region', { name: /column help/i })
    expect(csvAgain).toHaveTextContent('If needed, Preview sends the headers and every redacted line of this file to OpenAI primary to identify columns, activities, asset types and renamed securities.')
    expect(csvAgain.querySelector('details')).not.toHaveAttribute('open')
    expect(screen.queryByText(/original PDF will be sent/i)).not.toBeInTheDocument()
    expect(screen.queryByText('PDF and photos leave this app only after your explicit click below.')).not.toBeInTheDocument()
  })

  it('asks which currency the amounts are in, and keeps the other columns', async () => {
    const seen = csvImports(({ step, columns }) => step !== 'read' || columns
      ? { preview: previewData() }
      : openColumns({ missing: ['currency'], mapping: brokerageMapping, asked_ai: true }))
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText(/Choose below which currency its amounts are in/)).toBeVisible()
    expect(screen.getByLabelText('Amount')).toHaveValue('Net Cash')
    const currency = screen.getByLabelText('Currency of the amounts (optional)')
    fireEvent.change(currency, { target: { value: 'column:Price' } })
    fireEvent.change(currency, { target: { value: `all:${fx.account1.currency}` } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    // The first preview stopped before the lines, so this one lets AI read them.
    expect(seen[1]).toMatchObject({ step: 'read', consent: true, columns: { amount: 'Net Cash', currency_code: fx.account1.currency } })
    expect(seen[1].columns?.currency).toBeFalsy()
    expect(await screen.findByRole('button', { name: 'Import 2 new' })).toBeEnabled()
  })

  it('previews chosen columns without AI when the owner says so', async () => {
    const seen = csvImports(({ columns }) => columns ? { preview: previewData() } : openColumns({ missing: ['currency'], mapping: brokerageMapping, asked_ai: true }))
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await screen.findByText('Map your columns')
    expect(screen.getByText(/headers and every redacted line/i)).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Preview without AI' }))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toMatchObject({ step: 'read', consent: false, columns: { amount: 'Net Cash' } })
    expect(seen[1].config_version).toBeUndefined()
  })

  it('collapses the details again on a newly chosen CSV and keeps PDF wording out of the mapping stage', async () => {
    csvImports(() => openColumns())
    const { container } = renderModal()
    pickFile(container)
    const notice = await screen.findByRole('region', { name: /column help/i })
    ;(notice.querySelector('details') as HTMLDetailsElement).open = true
    pickFile(container, 'When,Memo,Amount\n', 'bank.csv')
    const fresh = await screen.findByRole('region', { name: /column help/i })
    expect(fresh.querySelector('details')).not.toHaveAttribute('open')

    fireEvent.click(screen.getByRole('button', { name: 'Preview without AI' }))
    expect(await screen.findByText('Map your columns')).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Rows from your file' })).toBeVisible()
    expect(screen.queryByText(/PDF|photo/i)).not.toBeInTheDocument()
  })
})

describe('CSV preview money in and out totals use effective signed cash (batch 4)', () => {
  const sellBuyRows = [
    { line: 4, date: '2026-12-15T00:00:00Z', amount: '2', cash: '-81', description: 'Buy Example, Inc.', symbol: 'ABC', activity: 'buy', status: 'new', confidence: 1, needs_review: false },
    { line: 5, date: '2026-12-17T00:00:00Z', amount: '-1', cash: '43', description: 'Sell Example', symbol: 'ABC', activity: 'sell', status: 'new', confidence: 1, needs_review: false },
  ]
  const dividendRows = [
    { line: 2, date: '2026-11-23T00:00:00Z', amount: '0.375', cash: '-30.00', description: 'Example Growth ETF DIVIDEND REINVESTMENT', symbol: 'XYZ', activity: 'buy', status: 'new', activity_from_ai: true, confidence: 1, needs_review: false },
    { line: 3, date: '2026-11-23T00:00:00Z', amount: '30.08', description: 'Example Growth ETF DIVIDEND (XYZ)', symbol: '', activity: 'dividend', status: 'new', confidence: 1, needs_review: false },
  ]

  it('counts each trade row’s signed cash, not its units, and leaves the detail values as printed', async () => {
    csvImports(() => ({ preview: previewData({ rows: sellBuyRows }) }))
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('2 new')).toBeInTheDocument()
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $43.00 (1) · Money out $81.00 (1)')
    const buyRow = screen.getByText('Buy Example, Inc.').closest('tr')!
    expect(buyRow).toHaveTextContent('2 ABC')
    expect(buyRow).toHaveTextContent('−$81.00')
    const sellRow = screen.getByText('Sell Example').closest('tr')!
    expect(sellRow).toHaveTextContent('−1 ABC')
    expect(sellRow).toHaveTextContent('$43.00')
  })

  it('says what every row is, who read it, and leaves plain bank money alone', async () => {
    const plain = { line: 4, date: '2026-11-24T00:00:00Z', amount: '-12.00', description: 'Corner shop', symbol: '', activity: '', status: 'new', confidence: 1, needs_review: false }
    const named = { ...plain, line: 5, description: 'Example Growth ETF (XYZ)', amount: '41.17', activity: 'dividend' }
    csvImports(() => ({ preview: previewData({ rows: [dividendRows[0], named, plain], total_rows: 3 }) }))
    const { container } = renderModal()
    pickFile(container, 'Activity,Quantity\n', 'semantics.csv')
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await screen.findByText('2 new')
    const row = (name: string) => screen.getByText(name).closest('tr')!
    expect(row('Example Growth ETF DIVIDEND REINVESTMENT')).toHaveTextContent('Buy · read by AI · Change')
    expect(row('Example Growth ETF (XYZ)')).toHaveTextContent('Dividend · Change')
    expect(row('Corner shop')).not.toHaveTextContent('Change')
    fireEvent.click(screen.getByRole('button', { name: 'Change activity for line 5' }))
    expect(screen.getByLabelText('Activity for line 5')).toHaveValue('dividend')
  })

  it('shows the file’s own word for money nobody could read, first among the new rows', () => {
    const rows = [
      { ...dividendRows[1], line: 2, activity: 'interest', symbol: undefined, description: 'Known' },
      { ...dividendRows[1], line: 3, activity: 'card activity', stated_activity: 'Card Activity', symbol: undefined, description: 'Unknown' },
    ]
    render(<PreviewSummary
      result={previewData({ rows }) as unknown as ImportResult}
      categories={[]} rowCategories={{}} disabled={false} onCardCategoryChange={vi.fn()}
    />)
    const unknown = screen.getByText('Unknown').closest('tr')!
    expect(unknown).toHaveTextContent('“Card Activity” in the file · Change')
    expect(unknown).not.toHaveTextContent('read by AI')
    expect(unknown.compareDocumentPosition(screen.getByText('Known').closest('tr')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // It holds nothing back: the field opens empty and only on request.
    expect(screen.queryByLabelText('Activity for line 3')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Change activity for line 3' }))
    expect(screen.getByLabelText('Activity for line 3')).toHaveValue('')
  })

  it('counts a reinvested dividend’s cash leg and the separate cash dividend once each', async () => {
    csvImports(() => ({ preview: previewData({ rows: dividendRows, total_rows: 2 }) }))
    const { container } = renderModal()
    pickFile(container, 'Activity,Quantity\n', 'semantics.csv')
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('2 new')).toBeInTheDocument()
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $30.08 (1) · Money out $30.00 (1)')
  })

  it('leaves stock-only transfers, duplicates, skipped and pending rows out while keeping ordinary cash rows', async () => {
    const rows = [
      { line: 2, date: '2026-12-01T00:00:00Z', amount: '100.00', description: 'Salary', status: 'new', confidence: 1, needs_review: false },
      { line: 3, date: '2026-12-02T00:00:00Z', amount: '-40.00', description: 'Rent', status: 'new', confidence: 1, needs_review: false },
      { line: 4, date: '2026-12-03T00:00:00Z', amount: '5', description: 'Transfer in', symbol: 'ABC', activity: 'transfer', status: 'new', confidence: 1, needs_review: false },
      { line: 5, date: '2026-12-04T00:00:00Z', amount: '0.1', description: 'Reward', symbol: 'ABC', activity: 'reward', status: 'new', confidence: 1, needs_review: false },
      { line: 6, date: '2026-12-05T00:00:00Z', amount: '2', cash: '-81', description: 'Duplicate trade', symbol: 'ABC', activity: 'buy', status: 'duplicate', confidence: 1, needs_review: false },
      { line: 7, date: '2026-12-06T00:00:00Z', amount: '3', cash: '-99', description: 'Skipped trade', symbol: 'ABC', activity: 'buy', status: 'error', error: 'Check signed trade units and cash', confidence: 1, needs_review: false },
      { line: 8, date: '2026-12-07T00:00:00Z', amount: '0.375', original_amount: '-55', description: 'Pending trade', symbol: 'ABC', activity: '', status: 'error', needs_activity: true, confidence: 1, needs_review: false },
    ]
    csvImports(() => ({ preview: previewData({ rows, total_rows: 7, new_count: 4, duplicate_count: 1, error_count: 2 }) }))
    const { container } = renderModal()
    pickFile(container, 'Activity,Quantity\n', 'semantics.csv')
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('4 new')).toBeInTheDocument()
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $100.00 (1) · Money out $40.00 (1)')
  })

  it('recounts from the latest preview after choosing an asset type, without adding the trades twice', async () => {
    const seen = csvImports(({ review }) => {
      const kind = review.asset_kinds?.ABC
      return { preview: previewData({
        version: kind ? `preview-${kind}` : 'preview-pending',
        rows: sellBuyRows,
        asset_types: [{ symbol: 'ABC', ...(kind ? { kind } : {}) }],
      }) }
    })
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/headers and every redacted line/i)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByRole('region', { name: 'Asset type for new symbols' })).toBeVisible()
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $43.00 (1) · Money out $81.00 (1)')

    fireEvent.change(screen.getByLabelText('Asset type for ABC'), { target: { value: 'equity' } })
    await waitFor(() => expect(seen).toHaveLength(2))
    await waitFor(() => expect(screen.getByLabelText('Asset type for ABC')).toHaveValue('equity'))
    expect(screen.getByText(/Money in/)).toHaveTextContent('Money in $43.00 (1) · Money out $81.00 (1)')

    // A newly chosen file never keeps the previous preview's totals.
    pickFile(container, 'Date,Description,Amount\n', 'other.csv')
    expect(screen.queryByText(/Money in/)).not.toBeInTheDocument()
  })
})

describe('what AI read about the symbols of a CSV', () => {
  const rename = { symbol: 'OLDA', to: 'NEWA', old: 'OLDA', now: 'NEWA', merged: true, from_ai: true }
  const oversold = (settled = false) => [{ symbol: 'NEWA', after: '-35', settled, same: [{ symbol: 'OLDA', to: 'NEWA', merged: true }] }]

  it('fills the types and the new symbol, keeps both in later previews and lets the owner change them', async () => {
    const seen = csvImports(({ review }) => {
      const apart = review.symbols?.OLDA === 'OLDA'
      const kind = (symbol: string, read: string) => {
        const chosen = review.asset_kinds?.[symbol]
        return { symbol, kind: chosen ?? read, from_ai: !chosen }
      }
      return { preview: previewData({
        version: 'preview-v2',
        renames: [{ ...rename, merged: !apart }],
        oversold: apart ? oversold(review.symbols?.NEWA === 'NEWA') : undefined,
        asset_types: [{ ...kind('NEWA', 'equity'), name: 'New Harbor Inc' }, kind('FNDA', 'fund')],
      }) }
    })
    const { container } = renderModal()
    pickFile(container)
    await screen.findByText(/Clicking Preview is your consent/)
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))

    const renamed = await screen.findByRole('region', { name: 'Renamed securities' })
    expect(renamed).toHaveTextContent('OLDA is now NEWA · read by AI · saved as NEWA')
    expect(screen.getByText('2 new symbols have their asset type · read by AI')).toBeInTheDocument()
    expect(screen.getByLabelText('Asset type for NEWA')).toHaveValue('equity')
    expect(screen.getByText('Nothing to decide.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Import 2 new' })).toBeEnabled()

    // The owner corrects a type. The rest that AI read stays.
    fireEvent.change(screen.getByLabelText('Asset type for FNDA'), { target: { value: 'equity' } })
    await waitFor(() => expect(seen).toHaveLength(2))
    // Only what the owner chose is sent. What AI read stays with the import.
    expect(seen[1]).toEqual({ step: 'preview', review: { asset_kinds: { FNDA: 'equity' } } })
    await waitFor(() => expect(screen.getByLabelText('Asset type for FNDA')).toHaveValue('equity'))
    expect(screen.getAllByText('Asset type · read by AI')).toHaveLength(1)

    fireEvent.click(screen.getByRole('button', { name: 'Keep OLDA and NEWA apart' }))
    const below = await screen.findByRole('region', { name: 'Below zero' })
    expect(below).toHaveTextContent('After this import, NEWA is at −35.')
    expect(screen.getByText(/1 thing to decide below/)).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Renamed securities' })).toHaveTextContent('OLDA may now be NEWA · read by AI · saved as two securities')
    // It is a warning. Import does not wait for it.
    expect(screen.getByRole('button', { name: 'Import 2 new' })).toBeEnabled()

    fireEvent.change(within(below).getByLabelText('Why NEWA is below zero'), { target: { value: 'NEWA' } })
    await waitFor(() => expect(screen.getByText('Nothing to decide.')).toBeInTheDocument())
    expect(seen[3].review.symbols).toEqual({ OLDA: 'OLDA', NEWA: 'NEWA' })

    fireEvent.change(screen.getByLabelText('Why NEWA is below zero'), { target: { value: 'OLDA' } })
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Below zero' })).not.toBeInTheDocument())
    expect(seen[4].review.symbols).toEqual({ OLDA: 'NEWA', NEWA: 'NEWA' })

    fireEvent.click(screen.getByRole('button', { name: 'Import 2 new' }))
    await waitFor(() => expect(seen).toHaveLength(6))
    expect(seen[5]).toEqual({ step: 'import', review: { symbols: { OLDA: 'NEWA', NEWA: 'NEWA' }, asset_kinds: { FNDA: 'equity' }, version: 'preview-v2' } })
  })
})
