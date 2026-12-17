import { fireEvent, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { OrganizeTransactions } from './OrganizeTransactions'

const API = '/api/v1'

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
    const since = '2026-12-15T20:00:00.123456Z'
    let analyses = 0
    let disabled = false
    let recovered = false
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      const base = { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'claude / claude-haiku-5-5' }
      if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 3 } })
      if (!body.analyze) {
        return HttpResponse.json({ data: {
          ...base, reanalyze_since: since, analysis_key: recovered ? 'fresh' : 'r0',
          pending_patterns: recovered ? 1 : 3,
          ...(disabled ? {} : { estimate: { patterns: recovered ? 1 : 3, calls: 1, input_tokens: 500, output_tokens: recovered ? 115 : 345, effort: recovered ? 'none' : 'medium' } }),
        } })
      }
      analyses++
      if (analyses === 1) return HttpResponse.json({ code: 'ANALYSIS_TIMEOUT', error: 'private provider text', pending_patterns: 1 }, { status: 502 })
      return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r2', saved_patterns: 1, pending_patterns: 0, calls: 1,
        groups: [{ key: 'saved', merchant: 'CAFE', count: 1, unreviewed: 1, account_id: 1, source: 'manual', direction: 'debit',
          amount: '-5', symbol: 'USD', from: 'Uncategorized', from_id: 0, to: 'Groceries', review: false,
          changes_category: true, budget_from: 'No active budget', budget_to: 'No active budget', sample: 'sample', reason: 'AI 91% · cafe' }] } })
    }))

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
    expect(bodies.filter(b => b.analyze)).toHaveLength(1)
    expect(bodies.every(b => b.dry_run === true)).toBe(true)

    // Retrying while still off keeps the original since and never starts work.
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(/Automatic categorization is off or not set up\./)
    const retries = bodies.filter(b => b.reanalyze && !b.analyze && b.since)
    expect(retries).toHaveLength(2)
    expect(retries.every(b => b.since === since)).toBe(true)
    expect(bodies.filter(b => b.analyze)).toHaveLength(1)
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
    expect(bodies.filter(b => b.analyze)).toHaveLength(1)
    expect(bodies.every(b => b.dry_run === true)).toBe(true)

    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(bodies.at(-1)).toEqual({ scope: 'organize', dry_run: true, reanalyze: true, since, analyze: true, analysis_key: 'fresh' })
    expect(bodies.filter(b => b.analyze && b.analysis_key === 'r0')).toHaveLength(1)
  })

  it('shows the normal zero-merchant message when the estimate is present but empty', async () => {
    const since = '2026-12-15T20:00:00.123456Z'
    let zero = false
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      const base = { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
      if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 1 } })
      if (!body.analyze) {
        return HttpResponse.json({ data: {
          ...base, reanalyze_since: since, analysis_key: zero ? 'empty' : 'r1', pending_patterns: 1,
          estimate: zero
            ? { patterns: 0, calls: 0, input_tokens: 0, output_tokens: 0, effort: 'none' }
            : { patterns: 1, calls: 1, input_tokens: 300, output_tokens: 145, effort: 'low' },
        } })
      }
      return HttpResponse.json({ code: 'PATTERN_CHANGED', error: 'patterns changed; preview again' }, { status: 409 })
    }))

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
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      const base = { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
      if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 1 } })
      if (!body.analyze) {
        const first = !('since' in body)
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r1', pending_patterns: 1,
          ...(first ? { estimate: { patterns: 1, calls: 1, input_tokens: 300, output_tokens: 145, effort: 'low' } } : {}) } })
      }
      return HttpResponse.json({ code: 'ANALYSIS_TIMEOUT', error: 'private', pending_patterns: 1 }, { status: 502 })
    }))

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    const alert = await screen.findByRole('alert')
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/Settings/)
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog', { name: 'Organize transactions' })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
