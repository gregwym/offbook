import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { delay, http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { OrganizeTransactions } from './OrganizeTransactions'

const API = '/api/v1'

function jobView(overrides: Record<string, unknown> = {}) {
  return {
    id: 1, state: 'running', reanalyze: true, since: '2026-12-15T20:00:00.123456Z',
    total_groups: 1, completed_groups: 0, remaining_groups: 1, failed_groups: 0,
    batches: 0, created_at: '2026-12-15T20:00:00Z', updated_at: '2026-12-15T20:00:00Z',
    ...overrides,
  }
}

const savedGroup = {
  key: 'saved', merchant: 'CAFE', count: 1, unreviewed: 1, account_id: 1, source: 'manual', direction: 'debit',
  amount: '-5', symbol: 'USD', from: 'Uncategorized', from_id: 0, to: 'Groceries', review: false,
  changes_category: true, budget_from: 'No active budget', budget_to: 'No active budget', sample: 'sample', reason: 'AI 91% · cafe',
}

// #962: an interrupted re-analysis is retried after automatic categorization
// was turned off in another tab. The refresh has no estimate then, so the
// dialog must explain why instead of offering a panel that cannot start.
describe('OrganizeTransactions re-analysis retry', () => {
  beforeEach(() => {
    resetStores()
  })

  function renderOrganizer() {
    renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
  }

  it('explains a missing estimate after retry and keeps retry and close without starting', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const since = '2026-12-15T20:00:00.123456Z'
    let disabled = false
    let recovered = false
    let finalRun = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        const base = { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'claude / claude-haiku-5-5' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 3 } })
        if (!body.since) {
          return HttpResponse.json({ data: {
            ...base, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 3,
            estimate: { patterns: 3, calls: 1, input_tokens: 500, output_tokens: 345, effort: 'medium' },
          } })
        }
        if (finalRun) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 0, groups: [savedGroup] } })
        }
        if (disabled) return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 1 } })
        return HttpResponse.json({ data: {
          ...base, reanalyze_since: since, analysis_key: 'fresh',
          pending_patterns: recovered ? 1 : 3,
          estimate: { patterns: recovered ? 1 : 3, calls: 1, input_tokens: 500, output_tokens: recovered ? 115 : 345, effort: recovered ? 'none' : 'medium' },
        } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        starts.push(body)
        if (body.analysis_key === 'fresh') {
          finalRun = true
          return HttpResponse.json({ data: jobView({ id: 2, state: 'completed', reanalyze: true, since, total_groups: 1, completed_groups: 1, remaining_groups: 0 }) })
        }
        return HttpResponse.json({ data: jobView({ state: 'failed', error_code: 'ANALYSIS_TIMEOUT', total_groups: 3, completed_groups: 2, remaining_groups: 1, failed_groups: 1 }) })
      }),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    let panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 3 merchants · 1 AI call · about 845 tokens')
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    let alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The AI provider timed out. 1 group not analyzed.')

    disabled = true
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(/Automatic categorization is off or not set up\./)
    expect(alert).toHaveTextContent(/Settings/)
    expect(alert).not.toHaveTextContent(/is turned off|has been turned off/i)
    expect(alert).not.toHaveTextContent(/Analyzing|timed out/i)
    expect(within(alert).getByRole('button', { name: 'Try again' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Close' })).toBeVisible()
    expect(screen.queryByRole('region', { name: 'Re-analyze all merchants' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Start' })).toBeNull()
    expect(screen.queryByText(/Estimate:/)).toBeNull()
    expect(bodies.at(-1)).toEqual({ scope: 'organize', dry_run: true, reanalyze: true, since })
    expect(starts).toEqual([{ action: 'start', reanalyze: true, since, analysis_key: 'r0' }])
    expect(bodies.every(b => b.dry_run === true)).toBe(true)

    // Retrying while still off keeps the original since and never starts work.
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(/Automatic categorization is off or not set up\./)
    const retries = bodies.filter(b => b.reanalyze && !('analyze' in b) && b.since)
    expect(retries.length).toBeGreaterThanOrEqual(3)
    expect(retries.every(b => b.since === since)).toBe(true)
    expect(starts).toHaveLength(1)
    expect(bodies.every(b => b.dry_run === true)).toBe(true)

    // Once categorization is on again, the retry offers the new estimate and
    // waits for Start. Start sends the new key, not the old one.
    disabled = false
    recovered = true
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 1 merchant · 1 AI call')
    expect(panel).toHaveTextContent('Thinking depth: None')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(starts).toHaveLength(1)
    expect(bodies.every(b => b.dry_run === true)).toBe(true)

    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(starts.at(-1)).toEqual({ action: 'start', reanalyze: true, since, analysis_key: 'fresh' })
  })

  it('shows the normal zero-merchant message when the estimate is present but empty', async () => {
    const since = '2026-12-15T20:00:00.123456Z'
    let zero = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        const base = { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 1 } })
        if (!body.since) {
          return HttpResponse.json({ data: {
            ...base, reanalyze_since: since, analysis_key: 'r1', pending_patterns: 1,
            estimate: { patterns: 1, calls: 1, input_tokens: 300, output_tokens: 145, effort: 'low' },
          } })
        }
        return HttpResponse.json({ data: {
          ...base, reanalyze_since: since, analysis_key: zero ? 'empty' : 'r1', pending_patterns: 1,
          estimate: zero
            ? { patterns: 0, calls: 0, input_tokens: 0, output_tokens: 0, effort: 'none' }
            : { patterns: 1, calls: 1, input_tokens: 300, output_tokens: 145, effort: 'low' },
        } })
      }),
      http.post(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: jobView({ state: 'failed', error_code: 'PATTERN_CHANGED' }) })),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    const alert = await screen.findByRole('alert')
    zero = true
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))

    const empty = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(empty).toHaveTextContent('No merchants to analyze.')
    expect(empty).not.toHaveTextContent(/Estimate:/)
    expect(within(empty).getByRole('button', { name: 'Start' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('closes the interrupted retry from the error state', async () => {
    const since = '2026-12-15T20:00:00.123456Z'
    let retry = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        const base = { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 1 } })
        if (!body.since) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r1', pending_patterns: 1,
            estimate: { patterns: 1, calls: 1, input_tokens: 300, output_tokens: 145, effort: 'low' } } })
        }
        if (retry) return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r1', pending_patterns: 1 } })
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r1', pending_patterns: 1,
          estimate: { patterns: 1, calls: 1, input_tokens: 300, output_tokens: 145, effort: 'low' } } })
      }),
      http.post(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: jobView({ state: 'failed', error_code: 'ANALYSIS_TIMEOUT' }) })),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    const alert = await screen.findByRole('alert')
    retry = true
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/Settings/)
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog', { name: 'Organize transactions' })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})

describe('OrganizeTransactions preparation recovery', () => {
  beforeEach(() => {
    resetStores()
  })

  function renderOrganizer() {
    renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
  }

  it('shows what it is doing during a slow estimate and retries the same estimate after a network failure', async () => {
    const bodies: Record<string, unknown>[] = []
    const since = '2026-12-15T20:00:00.123456Z'
    let offers = 0
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      const base = { dry_run: true, scanned: 4, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
      if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 2 } })
      if (body.analyze) throw new Error('Prepare failures must never send a paid batch')
      offers++
      await delay(40)
      if (offers === 1) return HttpResponse.error()
      return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 2,
        default_prompt: 'Consider evidence from transaction history.',
        estimate: { patterns: 2, calls: 1, input_tokens: 600, output_tokens: 300, effort: 'none' } } })
    }))

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Preparing the re-analysis estimate. This won’t call the model.')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Could not reach the server to prepare the re-analysis. Check your connection and try again.')
    expect(alert).not.toHaveTextContent(/provider|timed out|Settings/i)

    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Preparing the re-analysis estimate. This won’t call the model.')
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 2 merchants · 1 AI call · about 900 tokens')
    expect(panel).toHaveTextContent('Analysis runs on the server after you start')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
    ])
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('keeps an edited prompt and refuses a stale quote when refreshing the estimate times out', async () => {
    const bodies: Record<string, unknown>[] = []
    const original = 'Consider evidence from transaction history.'
    const custom = 'Keep refunds in their original category.'
    let offers = 0
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      const base = { dry_run: true, scanned: 4, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
      if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 3 } })
      if (body.analyze) throw new Error('Prepare failures must never send a paid batch')
      offers++
      if (offers === 1) {
        return HttpResponse.json({ data: { ...base, reanalyze_since: '2026-12-15T20:00:00.000001Z', analysis_key: 'r0',
          pending_patterns: 3, default_prompt: original,
          estimate: { patterns: 3, calls: 1, input_tokens: 900, output_tokens: 345, effort: 'low' } } })
      }
      if (offers === 2) {
        await delay(40)
        return HttpResponse.json({ error: 'gateway timeout' }, { status: 504 })
      }
      return HttpResponse.json({ data: { ...base, reanalyze_since: '2026-12-15T20:00:00.000002Z', analysis_key: 'r1',
        pending_patterns: 3, default_prompt: original, classification_prompt: body.classification_prompt,
        estimate: { patterns: 2, calls: 1, input_tokens: 700, output_tokens: 230, effort: 'low' } } })
    }))

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    let panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 3 merchants · 1 AI call')
    let field = await screen.findByRole('textbox', { name: 'Classification prompt' })
    expect(field).toHaveValue(original)
    fireEvent.change(field, { target: { value: custom } })
    expect(within(panel).queryByRole('button', { name: 'Start' })).toBeNull()
    fireEvent.click(within(panel).getByRole('button', { name: 'Update estimate' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Preparing the re-analysis estimate. This won’t call the model.')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The server could not prepare the re-analysis. Try again.')
    expect(alert).not.toHaveTextContent(/timed out|provider|Settings/i)
    expect(field).toHaveValue(custom)
    expect(panel).not.toHaveTextContent('Estimate: 3 merchants')
    expect(within(panel).queryByRole('button', { name: 'Start' })).toBeNull()

    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Preparing the re-analysis estimate. This won’t call the model.')
    panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 2 merchants · 1 AI call')
    field = await screen.findByRole('textbox', { name: 'Classification prompt' })
    expect(field).toHaveValue(custom)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true, classification_prompt: custom },
      { scope: 'organize', dry_run: true, reanalyze: true, classification_prompt: custom },
    ])
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('distinguishes stale and settings hints from a server failure while offering the estimate', async () => {
    const bodies: Record<string, unknown>[] = []
    let offers = 0
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      const base = { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
      if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 2 } })
      if (body.analyze) throw new Error('Prepare failures must never send a paid batch')
      offers++
      if (offers === 1) return HttpResponse.json({ code: 'PATTERN_CHANGED', error: 'patterns changed; preview again' }, { status: 409 })
      if (offers === 2) return HttpResponse.json({ code: 'ANALYSIS_SETTINGS', error: 'settings missing' }, { status: 400 })
      if (offers === 3) return HttpResponse.json({ error: 'unavailable' }, { status: 503 })
      return HttpResponse.json({ data: { ...base, reanalyze_since: '2026-12-15T20:00:00.123456Z', analysis_key: 'r0',
        pending_patterns: 1, estimate: { patterns: 1, calls: 1, input_tokens: 300, output_tokens: 145, effort: 'none' } } })
    }))

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    let alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Transactions changed during the analysis.')
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Choose a model and turn on categorization in Settings.')
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The server could not prepare the re-analysis. Try again.')
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 1 merchant · 1 AI call')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(bodies).toHaveLength(5)
    expect(bodies.every(b => b.dry_run === true)).toBe(true)
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('shows what it is doing during a slow preview and retries only the preview after a network failure', async () => {
    const bodies: Record<string, unknown>[] = []
    let previews = 0
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      previews++
      await delay(40)
      if (previews === 1) return HttpResponse.error()
      return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: '' } })
    }))

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Checking transactions and building choices…')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Could not reach the server to finish organizing. Check your connection and try again.')
    expect(alert).not.toHaveTextContent(/provider|Settings/i)
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Checking transactions and building choices…')
    expect(await screen.findByText('Nothing to organize.')).toBeVisible()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true },
    ])
    expect(bodies.some(b => b.analyze)).toBe(false)
    expect(bodies.every(b => b.dry_run === true)).toBe(true)
  })

  it('keeps the scan since when an interrupted scan refresh fails and retries without analyzing', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const since = '2026-12-15T20:00:00.123456Z'
    let sinceCalls = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        const base = { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 2 } })
        if (!body.since) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 2,
            estimate: { patterns: 2, calls: 1, input_tokens: 600, output_tokens: 230, effort: 'none' } } })
        }
        sinceCalls++
        if (sinceCalls === 1) {
          // failJob's refresh after the failed background job
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 1 } })
        }
        if (sinceCalls === 2) {
          await delay(40)
          return HttpResponse.error()
        }
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'fresh', pending_patterns: 1,
          estimate: { patterns: 1, calls: 1, input_tokens: 350, output_tokens: 115, effort: 'none' } } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        starts.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: jobView({ state: 'failed', error_code: 'ANALYSIS_TIMEOUT' }) })
      }),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    let panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    let alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The AI provider timed out. 1 group not analyzed.')
    expect(alert).not.toHaveTextContent(/private/)

    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Refreshing the estimate for the remaining work. This won’t call the model.')
    alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Could not reach the server to prepare the re-analysis. Check your connection and try again.')
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Refreshing the estimate for the remaining work. This won’t call the model.')
    panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 1 merchant · 1 AI call')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(starts).toEqual([{ action: 'start', reanalyze: true, since, analysis_key: 'r0' }])
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
    ])
    expect(bodies.some(b => b.analyze)).toBe(false)
    expect(bodies.every(b => b.dry_run === true)).toBe(true)
  })
})

it('edits an entire scan, refreshes the quote before starting, resumes and restores the default', async () => {
  resetStores()
  const custom = 'Give refunds their original expense category.'
  const original = 'Consider evidence from transaction history.'
  const starts: Record<string, unknown>[] = []
  let n = 0
  let completedScan = false
  let finalScanRows = false
  const sinceFor = () => `2026-12-15T20:00:00.${String(++n).padStart(6, '0')}Z`
  server.use(
    http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      const base = { dry_run: true, scanned: 4, updated: 0, skipped_manual: 0, model: 'openai / model' }
      if (!body.reanalyze) return HttpResponse.json({ data: { ...base, pending_patterns: 4 } })
      if (body.since) {
        if (completedScan) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: body.since, classification_prompt: body.classification_prompt,
            pending_patterns: 0, scan_rows: finalScanRows ? [{ transaction_id: 1 }, { transaction_id: 2 }] : [] } })
        }
        return HttpResponse.json({ data: { ...base, reanalyze_since: body.since, analysis_key: 'continued',
          classification_prompt: body.classification_prompt, pending_patterns: 2,
          default_prompt: original, estimate: { patterns: 2, calls: 2, input_tokens: 800, output_tokens: 420, effort: 'medium' } } })
      }
      const since = body.classification_prompt === original ? sinceFor() : body.classification_prompt ? sinceFor() : sinceFor()
      return HttpResponse.json({ data: { ...base, default_prompt: original,
        classification_prompt: body.classification_prompt === original ? undefined : body.classification_prompt,
        reanalyze_since: since, analysis_key: body.classification_prompt ? 'new-custom' : 'new',
        pending_patterns: 4, estimate: { patterns: 4, calls: 2, input_tokens: 800, output_tokens: 420, effort: 'medium' } } })
    }),
    http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      starts.push(body)
      if (starts.length === 1) {
        return HttpResponse.json({ data: jobView({ state: 'failed', error_code: 'ANALYSIS_TIMEOUT', since: body.since,
          classification_prompt: body.classification_prompt,
          total_groups: 4, completed_groups: 2, remaining_groups: 2, failed_groups: 2 }) })
      }
      completedScan = true
      if (starts.length === 3) finalScanRows = true
      return HttpResponse.json({ data: jobView({ id: starts.length, state: 'completed', reanalyze: true, since: body.since,
        classification_prompt: body.classification_prompt, total_groups: 2, completed_groups: 2, remaining_groups: 0 }) })
    }),
  )
  renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
  const click = async (name: string) => fireEvent.click(await screen.findByRole('button', { name }))
  await click('Organize transactions')
  await click('Re-analyze all merchants')
  const field = () => screen.findByRole('textbox', { name: 'Classification prompt' })
  expect(await field()).toHaveValue(original)
  fireEvent.change(await field(), { target: { value: custom } })
  expect(screen.queryByRole('button', { name: 'Start' })).toBeNull()
  await click('Update estimate')
  expect(starts).toHaveLength(0)
  await click('Start')
  const alert = await screen.findByRole('alert')
  expect(alert).toHaveTextContent('The AI provider timed out. 2 groups not analyzed.')
  fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
  expect(await field()).toHaveValue(custom)
  expect(starts).toHaveLength(1)
  await click('Start')
  await screen.findByRole('button', { name: 'Edit prompt and re-analyze' })
  expect(starts).toHaveLength(2)
  await click('Edit prompt and re-analyze')
  expect(await field()).toHaveValue(custom)
  for (const b of starts.slice(0, 2)) {
    expect(b).toMatchObject({ action: 'start', reanalyze: true, since: starts[0].since, classification_prompt: custom })
  }
  await click('Restore default')
  await click('Update estimate')
  await click('Start')
  await screen.findByRole('button', { name: 'Edit prompt and re-analyze' })
  expect(await screen.findByRole('button', { name: 'Download 2 ledger rows (JSON)' })).toBeEnabled()
  expect(starts).toHaveLength(3)
  expect(starts[2].classification_prompt).toBeUndefined()
  expect(starts[2].since).not.toEqual(starts[0].since)
})

describe('OrganizeTransactions background progress', () => {
  beforeEach(() => {
    resetStores()
  })

  function renderOrganizer() {
    renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
  }

  it('shows completed, remaining and failed groups, pauses, continues and finishes without page batches', async () => {
    const applyBodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const actions: string[] = []
    let status = jobView({ id: 7, reanalyze: false, since: undefined, total_groups: 3, completed_groups: 0, remaining_groups: 3, failed_groups: 0 })
    let previews = 0
    let finishAfterPoll = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        applyBodies.push(body)
        previews++
        if (previews === 1) {
          return HttpResponse.json({ data: { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'openai / demo',
            analysis_key: 'k0', pending_patterns: 3, groups: [], options: [] } })
        }
        return HttpResponse.json({ data: { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'openai / demo',
          pending_patterns: 0, groups: [savedGroup], options: [{ id: 1, name: 'Groceries', budget: 'No active budget' }] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        const action = String(body.action)
        if (action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: status })
        }
        actions.push(action)
        if (action === 'pause') {
          status = jobView({ ...status, state: 'paused', completed_groups: 1, remaining_groups: 2 })
          return HttpResponse.json({ data: status })
        }
        if (action === 'resume') {
          status = jobView({ ...status, state: 'running', completed_groups: 2, remaining_groups: 1 })
          finishAfterPoll = true
          return HttpResponse.json({ data: status })
        }
        return HttpResponse.json({ data: status })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({
        data: finishAfterPoll
          ? { ...status, state: 'completed', completed_groups: 3, remaining_groups: 0, failed_groups: 0 }
          : status,
      })),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByText('Analyze new merchants'))
    expect(await screen.findByText('Completed 0 groups · Remaining 3 · Failed 0')).toBeVisible()
    expect(starts).toEqual([{ action: 'start', analysis_key: 'k0' }])
    expect(applyBodies.some(b => b.analyze)).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: 'Pause' }))
    expect(await screen.findByText('Completed 1 group · Remaining 2 · Failed 0')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Continue' })).toBeVisible()
    expect(actions).toEqual(['pause'])

    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('Completed 2 groups · Remaining 1 · Failed 0')).toBeVisible()
    expect(await screen.findByText('Ready · 1 transaction')).toBeVisible()
    expect(actions).toEqual(['pause', 'resume'])
    expect(starts).toHaveLength(1)
    expect(applyBodies.some(b => b.analyze)).toBe(false)
  })

  it('keeps saved suggestions after a partial failure and retries only the unfinished job', async () => {
    const applyBodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const actions: string[] = []
    let previews = 0
    let status = jobView({ id: 9, reanalyze: false, since: undefined, total_groups: 2, completed_groups: 0, remaining_groups: 2, failed_groups: 0 })
    let completePolls = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        applyBodies.push(body)
        previews++
        if (previews === 1) {
          return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / demo',
            analysis_key: 'k1', pending_patterns: 2 } })
        }
        return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / demo',
          pending_patterns: previews === 2 ? 1 : 0, groups: [savedGroup] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        const action = String(body.action)
        if (action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: status })
        }
        actions.push(action)
        if (action === 'retry') {
          status = jobView({ ...status, state: 'running', completed_groups: 1, remaining_groups: 1, failed_groups: 0 })
          completePolls = true
          return HttpResponse.json({ data: status })
        }
        return HttpResponse.json({ data: status })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: completePolls
        ? { ...status, state: 'completed', completed_groups: 2, remaining_groups: 0, failed_groups: 0 }
        : { ...status, state: 'failed', error_code: 'ANALYSIS_INVALID', completed_groups: 1, remaining_groups: 1, failed_groups: 1 } })),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByText('Analyze new merchants'))
    expect(await screen.findByText(/Completed 1 group · Remaining 1 · Failed 1/)).toBeVisible()
    expect(await screen.findByText('The model returned unusable suggestions. 1 group not analyzed.')).toBeVisible()
    expect(screen.getByText('Ready · 1 transaction')).toBeVisible()
    expect(starts).toHaveLength(1)

    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(actions).toEqual(['retry']))
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(starts).toHaveLength(1)
    expect(applyBodies.some(b => b.analyze)).toBe(false)
  })

  it('restores a persisted server job on open and keeps it running when the dialog is closed', async () => {
    const applyBodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const actions: string[] = []
    let previews = 0
    let pollDone = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        applyBodies.push(body)
        previews++
        if (previews === 1) {
          return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / demo',
            pending_patterns: 2, analysis_key: 'k0' } })
        }
        if (previews === 2) {
          return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / demo',
            pending_patterns: 1, analysis_key: 'k0', analysis_job: jobView({
              id: 10, reanalyze: false, since: undefined, total_groups: 2, completed_groups: 1, remaining_groups: 1, failed_groups: 0,
            }) } })
        }
        return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / demo',
          pending_patterns: 0, groups: [savedGroup] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: jobView({
            id: 10, reanalyze: false, since: undefined, total_groups: 2, completed_groups: 0, remaining_groups: 2, failed_groups: 0,
          }) })
        }
        actions.push(String(body.action))
        return HttpResponse.json({ data: jobView({ id: 10, state: 'paused' }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: jobView({
        id: 10, reanalyze: false, since: undefined, state: pollDone ? 'completed' : 'running',
        total_groups: 2, completed_groups: pollDone ? 2 : 1, remaining_groups: pollDone ? 0 : 1, failed_groups: 0,
      }) })),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByText('Analyze new merchants'))
    expect(await screen.findByText('Completed 0 groups · Remaining 2 · Failed 0')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog', { name: 'Organize transactions' })).toBeNull()
    expect(actions).toEqual([])

    // Reopening sees the persisted running job from the server preview,
    // then finishes from server progress and shows the saved suggestion.
    pollDone = true
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Completed 1 group · Remaining 1 · Failed 0')).toBeVisible()
    expect(await screen.findByText('Ready · 1 transaction')).toBeVisible()
    expect(starts).toHaveLength(1)
    expect(actions).toEqual([])
    expect(applyBodies.some(b => b.analyze)).toBe(false)
  })
  it('shows global category suggestions read-only and retries only a failed summary', async () => {
    const applyBodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const actions: string[] = []
    const since = '2026-12-15T20:00:00.123456Z'
    const suggestion = {
      action: 'rename', category_id: 7, category_slug: 'synthetic-coffee', category: 'Synthetic Coffee',
      before: 'Synthetic Dining › Synthetic Coffee', after: 'Synthetic Dining › Synthetic Cafes',
      proposed_name: 'Synthetic Cafes', reason: 'Most synthetic visits are cafe stops.',
      examples: ['Synthetic Coffee Morning'], confidence: 0.92,
      usage: { transactions: 12, splits: 1, rules: 2, budgets: 1, subcategories: 0 },
    }
    let summarySucceeded = false
    let polls = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        applyBodies.push(body)
        const base = { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'openai / demo' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 0 } })
        if (!body.since) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 2,
            estimate: { patterns: 2, calls: 3, input_tokens: 900, output_tokens: 420, effort: 'none' } } })
        }
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 0, groups: [savedGroup],
          ...(summarySucceeded ? { category_suggestions: [suggestion] } : {}) } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        const action = String(body.action)
        if (action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: jobView({ id: 21, reanalyze: true, since, total_groups: 2, completed_groups: 0, remaining_groups: 2 }) })
        }
        actions.push(action)
        return HttpResponse.json({ data: jobView({ id: 21, reanalyze: true, since, state: 'running', summary_state: 'pending',
          total_groups: 2, completed_groups: 2, remaining_groups: 0 }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => {
        polls++
        if (polls === 1) {
          return HttpResponse.json({ data: jobView({ id: 21, reanalyze: true, since, state: 'failed', error_code: 'ANALYSIS_INVALID',
            summary_state: 'failed', total_groups: 2, completed_groups: 2, remaining_groups: 0, failed_groups: 0 }) })
        }
        if (summarySucceeded) {
          return HttpResponse.json({ data: jobView({ id: 21, reanalyze: true, since, state: 'completed', summary_state: 'completed',
            total_groups: 2, completed_groups: 2, remaining_groups: 0, failed_groups: 0 }) })
        }
        return HttpResponse.json({ data: jobView({ id: 21, reanalyze: true, since, state: 'running', summary_state: 'pending',
          total_groups: 2, completed_groups: 2, remaining_groups: 0, failed_groups: 0 }) })
      }),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 2 merchants · 3 AI calls')
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The model returned unusable suggestions. Existing category suggestions could not be completed.')
    expect(alert).toHaveTextContent('Analyzed groups are saved below; Try again only retries the existing category suggestions.')
    expect(screen.queryByRole('region', { name: 'Suggested category changes' })).toBeNull()

    summarySucceeded = true
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    const suggestions = await screen.findByRole('region', { name: 'Suggested category changes' })
    expect(suggestions).toHaveTextContent('Suggestions only. Applying transactions below does not change existing categories.')
    expect(suggestions).toHaveTextContent('Rename · Synthetic Coffee')
    expect(suggestions).toHaveTextContent('Before: Synthetic Dining › Synthetic Coffee')
    expect(suggestions).toHaveTextContent('After: Synthetic Dining › Synthetic Cafes')
    expect(suggestions).toHaveTextContent('Most synthetic visits are cafe stops.')
    expect(suggestions).toHaveTextContent('Examples: Synthetic Coffee Morning')
    expect(suggestions).toHaveTextContent('Impact: 12 transactions · 1 split · 2 rules · 1 budget')
    expect(within(suggestions).queryByRole('button')).toBeNull()
    expect(actions).toEqual(['retry'])
    expect(starts).toHaveLength(1)
    expect(applyBodies.some(b => Boolean(b.analyze))).toBe(false)
  })

  it('shows a summary-only estimate and starts the existing category review', async () => {
    const starts: Record<string, unknown>[] = []
    const since = '2026-12-15T20:00:00.123456Z'
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        const base = { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'openai / demo' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 0 } })
        if (!body.since) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'summary-only', pending_patterns: 0,
            estimate: { patterns: 0, calls: 1, input_tokens: 1200, output_tokens: 240, effort: 'none' } } })
        }
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 0, groups: [savedGroup] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        starts.push(body)
        return HttpResponse.json({ data: jobView({ id: 23, reanalyze: true, since, state: 'running', summary_state: 'pending',
          total_groups: 0, completed_groups: 0, remaining_groups: 0, failed_groups: 0 }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: jobView({ id: 23, reanalyze: true, since,
        state: 'completed', summary_state: 'completed', total_groups: 0, completed_groups: 0, remaining_groups: 0, failed_groups: 0 }) })),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).not.toHaveTextContent('No merchants to analyze.')
    expect(panel).toHaveTextContent('Estimate: 0 merchants · 1 AI call · about 1k tokens')
    const start = within(panel).getByRole('button', { name: 'Start' })
    expect(start).toBeEnabled()
    fireEvent.click(start)
    await waitFor(() => expect(starts).toEqual([
      { action: 'start', reanalyze: true, since, analysis_key: 'summary-only' },
    ]))
    expect(await screen.findByText('Review transactions')).toBeVisible()
  })

  it('hides the category suggestions section when the summary is empty', async () => {
    const since = '2026-12-15T20:00:00.123456Z'
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        const base = { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / demo' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 0 } })
        if (!body.since) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 1,
            estimate: { patterns: 1, calls: 2, input_tokens: 500, output_tokens: 330, effort: 'none' } } })
        }
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 0, groups: [savedGroup] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') {
          return HttpResponse.json({ data: jobView({ id: 22, reanalyze: true, since, total_groups: 1, completed_groups: 0, remaining_groups: 1 }) })
        }
        return HttpResponse.json({ data: jobView({ id: 22, reanalyze: true, since }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: jobView({ id: 22, reanalyze: true, since,
        state: 'completed', summary_state: 'completed', total_groups: 1, completed_groups: 1, remaining_groups: 0, failed_groups: 0 }) })),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(screen.queryByRole('region', { name: 'Suggested category changes' })).toBeNull()
  })

  it('discards a running job, clears stale progress, and refreshes without auto-starting', async () => {
    const applies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const actions: Record<string, unknown>[] = []
    let discarded = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        applies.push(body)
        return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / demo',
          analysis_key: 'k0', pending_patterns: 2,
          ...(discarded ? {} : { groups: [savedGroup] }) } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: jobView({ id: 31, reanalyze: false, since: undefined,
            total_groups: 2, completed_groups: 0, remaining_groups: 2, failed_groups: 0 }) })
        }
        actions.push(body)
        discarded = true
        return HttpResponse.json({ data: jobView({ id: 31, reanalyze: false, since: undefined, state: 'discarded',
          discarded_at: '2026-12-19T23:10:00Z', total_groups: 2, completed_groups: 1, remaining_groups: 0, failed_groups: 0 }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: jobView({
        id: 31, reanalyze: false, since: undefined, state: discarded ? 'discarded' : 'running',
        total_groups: 2, completed_groups: 0, remaining_groups: 2, failed_groups: 0 }) })),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByText('Analyze new merchants'))
    expect(await screen.findByText('Completed 0 groups · Remaining 2 · Failed 0')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(actions).toEqual([{ action: 'discard', job_id: 31 }]))
    expect(await screen.findByText('Analysis discarded.')).toBeVisible()
    await waitFor(() => expect(screen.queryByText(/Completed 0 groups/)).toBeNull())
    expect(screen.queryByText('Ready · 1 transaction')).toBeNull()
    expect(screen.getByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
    expect(starts).toEqual([{ action: 'start', analysis_key: 'k0' }])
    expect(applies.at(-1)).toEqual({ scope: 'organize', dry_run: true })
    expect(applies.some(b => Boolean(b.analyze) || Boolean(b.reanalyze))).toBe(false)
  })

  it('discards a failed job from its alert without retrying', async () => {
    const starts: Record<string, unknown>[] = []
    const actions: Record<string, unknown>[] = []
    let previews = 0
    let discarded = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async () => {
        previews++
        const base = { dry_run: true, scanned: 1, updated: 0, skipped_manual: 0, model: 'openai / demo', pending_patterns: 1 }
        if (previews === 1) return HttpResponse.json({ data: { ...base, analysis_key: 'k0' } })
        return HttpResponse.json({ data: { ...base, analysis_key: 'k0', ...(discarded ? {} : { groups: [savedGroup] }) } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: jobView({ id: 32, reanalyze: false, since: undefined,
            total_groups: 1, completed_groups: 0, remaining_groups: 1, failed_groups: 0 }) })
        }
        actions.push(body)
        discarded = true
        return HttpResponse.json({ data: jobView({ id: 32, reanalyze: false, since: undefined, state: 'discarded',
          discarded_at: '2026-12-19T23:11:00Z', total_groups: 1, completed_groups: 0, remaining_groups: 0, failed_groups: 0 }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: jobView({
        id: 32, reanalyze: false, since: undefined, state: 'failed', error_code: 'ANALYSIS_TIMEOUT',
        total_groups: 1, completed_groups: 0, remaining_groups: 1, failed_groups: 1 }) })),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByText('Analyze new merchants'))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The AI provider timed out. 1 group not analyzed.')
    fireEvent.click(within(alert).getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(actions).toEqual([{ action: 'discard', job_id: 32 }]))
    expect(await screen.findByText('Analysis discarded.')).toBeVisible()
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(screen.queryByText('Ready · 1 transaction')).toBeNull()
    expect(starts).toHaveLength(1)
    expect(actions.some(a => a.action === 'retry' || a.action === 'resume')).toBe(false)
  })

  it('shows Discard for an unapplied completed round from the preview and removes stale suggestions', async () => {
    const actions: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    let discarded = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (!body.dry_run) return HttpResponse.json({ data: { dry_run: false, scanned: 1, updated: 0, skipped_manual: 0 } })
        return HttpResponse.json({ data: { dry_run: true, scanned: 1, updated: 0, skipped_manual: 0, model: 'openai / demo',
          pending_patterns: discarded ? 1 : 0, groups: discarded ? [] : [savedGroup],
          analysis_round: jobView({ id: 33, state: discarded ? 'discarded' : 'completed', reanalyze: false, since: undefined,
            discarded_at: discarded ? '2026-12-19T23:12:00Z' : undefined,
            total_groups: 1, completed_groups: 1, remaining_groups: 0, failed_groups: 0 }) } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') starts.push(body)
        actions.push(body)
        discarded = true
        return HttpResponse.json({ data: jobView({ id: 33, state: 'discarded', reanalyze: false, since: undefined,
          discarded_at: '2026-12-19T23:12:00Z', total_groups: 1, completed_groups: 1, remaining_groups: 0, failed_groups: 0 }) })
      }),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Ready · 1 transaction')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(actions).toEqual([{ action: 'discard', job_id: 33 }]))
    expect(await screen.findByText('Analysis discarded.')).toBeVisible()
    await waitFor(() => expect(screen.queryByText('Ready · 1 transaction')).toBeNull())
    expect(screen.getByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
    expect(starts).toEqual([])
  })

  it('keeps Discard and Undo available after a partial apply', async () => {
    const actions: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const undone: number[] = []
    let applied = false
    let discarded = false
    const round = () => jobView({ id: 34, state: discarded ? 'discarded' : 'completed', reanalyze: false, since: undefined,
      discarded_at: discarded ? '2026-12-19T23:13:00Z' : undefined,
      total_groups: 2, completed_groups: 2, remaining_groups: 0, failed_groups: 0 })
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (!body.dry_run) {
          applied = true
          return HttpResponse.json({ data: { dry_run: false, scanned: 2, updated: 1, recategorized: 1, skipped_manual: 0,
            run_id: 44, analysis_round: round() } })
        }
        return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / demo',
          pending_patterns: applied ? 1 : 0, groups: applied ? [] : [savedGroup],
          options: [{ id: 1, name: 'Groceries', budget: 'No active budget' }], analysis_round: round() } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') starts.push(body)
        actions.push(body)
        discarded = true
        return HttpResponse.json({ data: round() })
      }),
      http.post(`${API}/categorization-rules/apply-runs/:id/undo`, ({ params }) => {
        undone.push(Number(params.id))
        return HttpResponse.json({ data: { id: 44, scope: 'organize', rows_changed: 1, rows_restored: 1,
          created_at: '2026-12-19T23:13:00Z', undone_at: '2026-12-19T23:14:00Z' } })
      }),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply to 1 transaction' }))
    expect(await screen.findByText('1 changed category.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Undo' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(actions).toEqual([{ action: 'discard', job_id: 34 }]))
    expect(await screen.findByText('Analysis discarded.')).toBeVisible()
    expect(starts).toEqual([])
    expect(screen.getByRole('button', { name: 'Undo' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    await waitFor(() => expect(undone).toEqual([44]))
    expect(await screen.findByText(/Undone: 1 transaction is back as it was/)).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Undo' })).toBeNull()
  })

  it('clears an old tab when its job was discarded elsewhere and does not finish or restart it', async () => {
    const applies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    let polled = false
    let refreshed = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        applies.push(body)
        if (refreshed) {
          return HttpResponse.json({ data: { dry_run: true, scanned: 1, updated: 0, skipped_manual: 0, model: 'openai / demo',
            pending_patterns: 1, groups: [] } })
        }
        return HttpResponse.json({ data: { dry_run: true, scanned: 1, updated: 0, skipped_manual: 0, model: 'openai / demo',
          analysis_key: 'k0', pending_patterns: 1, groups: [savedGroup] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: jobView({ id: 35, reanalyze: false, since: undefined,
            total_groups: 1, completed_groups: 0, remaining_groups: 1, failed_groups: 0 }) })
        }
        return HttpResponse.json({ data: jobView({ id: 35, reanalyze: false, since: undefined, state: 'discarded',
          discarded_at: '2026-12-19T23:14:00Z' }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => {
        polled = true
        refreshed = true
        return HttpResponse.json({ data: jobView({ id: 35, reanalyze: false, since: undefined, state: 'discarded',
          discarded_at: '2026-12-19T23:14:00Z', discard_note: 'Older cached suggestions were kept.' }) })
      }),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByText('Analyze new merchants'))
    await waitFor(() => expect(polled).toBe(true))
    expect(await screen.findByText('Older cached suggestions were kept.')).toBeVisible()
    await waitFor(() => expect(screen.queryByText('Ready · 1 transaction')).toBeNull())
    expect(starts).toHaveLength(1)
    expect(applies.at(-1)).toEqual({ scope: 'organize', dry_run: true })
    expect(applies.some(b => Boolean(b.analyze) || Boolean(b.reanalyze))).toBe(false)
  })

})
