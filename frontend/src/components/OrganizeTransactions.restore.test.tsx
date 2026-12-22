import { fireEvent, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { OrganizeTransactions } from './OrganizeTransactions'

const API = '/api/v1'
const options = [
  { id: 1, name: 'Groceries', budget: 'No active budget', can_parent: true },
  { id: 2, name: 'Dining', budget: 'No active budget', can_parent: true },
]

const baseGroup = {
  key: 'a', merchant: 'Corner Market', direction: 'debit', source: 'manual', account_id: 1,
  sample: '2026-05-02 · -5 USD', count: 1, unreviewed: 1, from: 'Uncategorized', from_id: 0,
  to: 'Groceries', reason: 'AI 91% · cafe', review: false, changes_category: true, changes_tags: false,
  marks_reviewed: true, amount: '-5', symbol: 'USD', budget_from: 'No active budget', budget_to: 'No active budget',
}

const since = '2026-12-19T21:30:00Z'
const prompt = 'Keep suggestions careful and explain the clue.'

const round = (overrides: Record<string, unknown> = {}) => ({
  id: 77, state: 'completed', reanalyze: true, since, classification_prompt: prompt,
  total_groups: 3, completed_groups: 3, remaining_groups: 0, failed_groups: 0,
  created_at: since, updated_at: '2026-12-19T21:46:00Z', ...overrides,
})

const preview = (overrides: Record<string, unknown> = {}) => ({
  data: {
    dry_run: true, scanned: 7, updated: 0, skipped_manual: 0, pending_patterns: 0,
    inbox: { total: 7 }, options, ...overrides,
  },
})

const newCategoryGroup = {
  ...baseGroup, key: 'coffee', merchant: 'Cafe', count: 2, unreviewed: 2, create: true, reliable: true,
  review: true, parent: 'Dining', to: 'Coffee', changes_category: true, reason: 'AI 95% · coffee shop',
}

const changeExistingGroup = {
  ...baseGroup, key: 'store', merchant: 'STORE', count: 4, unreviewed: 0, from: 'Dining', from_id: 2,
  to: 'Groceries', create: false, review: true, changes_category: true,
  reason: 'AI suggests Groceries instead of Dining · 91% · weekly food',
}

const reviewGroup = {
  ...baseGroup, key: 'kiosk', merchant: 'KIOSK', count: 1, unreviewed: 1,
  from: 'Uncategorized', from_id: 0, to: 'Uncategorized', review: true, no_suggestion: true,
  changes_category: false, reason: 'No reliable match',
}

describe('OrganizeTransactions completed re-analysis restore (#1031)', () => {
  beforeEach(() => {
    resetStores()
  })

  function renderOrganizer() {
    renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
  }

  it('restores the completed re-analysis round and groups AI changes to existing categories', async () => {
    const bodies: Record<string, unknown>[] = []
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      if (!body.reanalyze) {
        return HttpResponse.json(preview({ groups: [baseGroup], analysis_round: round() }))
      }
      return HttpResponse.json(preview({
        groups: [newCategoryGroup, changeExistingGroup, reviewGroup], analysis_round: round(),
      }))
    }))

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Confirm new categories')).toBeVisible()
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since, classification_prompt: prompt },
    ])
    expect(screen.getByText('Results from the analysis on Dec 19, 2026')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()

    expect(screen.getByRole('button', { name: 'Discard' })).toBeVisible()
    const changed = screen.getByRole('checkbox', { name: 'Select STORE' })
    expect(changed).not.toBeChecked()
    expect(screen.getByText('AI suggests Groceries instead of Dining · 91% · weekly food')).toBeVisible()

    // One table sorted by need: choice/risk first, then existing-category
    // changes, then ready rows.
    const storeRow = changed.closest('tr')!
    const kioskRow = screen.getByRole('button', { name: 'Category for KIOSK' }).closest('tr')!
    const cafeRow = screen.getByRole('button', { name: 'Category for Cafe' }).closest('tr')!
    expect(kioskRow.compareDocumentPosition(storeRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(storeRow.compareDocumentPosition(cafeRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(storeRow.textContent).toContain('Dining')
    expect(storeRow.textContent).toContain('Groceries')

    fireEvent.click(changed)
    expect(changed).toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(screen.getByText('Dining → Groceries')).toBeVisible()
  })

  it('does not restore a discarded analysis_round', async () => {
    const bodies: Record<string, unknown>[] = []
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      return HttpResponse.json(preview({
        groups: [baseGroup],
        analysis_round: round({ state: 'discarded', discarded_at: '2026-12-19T23:00:00Z' }),
      }))
    }))

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(bodies).toEqual([{ scope: 'organize', dry_run: true }])
    expect(screen.queryByText(/Results from the analysis on/)).toBeNull()
    expect(screen.queryByText(/AI would change existing categories/)).toBeNull()
  })

  it('shows pending analysis and starts Analyze new merchants from the restored round view', async () => {
    const bodies: Record<string, unknown>[] = []
    const actions: Record<string, unknown>[] = []
    let restoredCalls = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        if (!body.reanalyze) {
          return HttpResponse.json(preview({ groups: [baseGroup], analysis_round: round() }))
        }
        restoredCalls++
        if (restoredCalls === 1) {
          return HttpResponse.json(preview({
            model: 'openai / demo', analysis_key: 'restored-key', pending_patterns: 2,
            groups: [newCategoryGroup, changeExistingGroup], analysis_round: round(),
          }))
        }
        return HttpResponse.json(preview({
          model: 'openai / demo', analysis_key: 'after-key', pending_patterns: 0,
          groups: [baseGroup], analysis_round: round(),
        }))
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        actions.push(body)
        return HttpResponse.json({ data: round({ state: 'completed' }) })
      }),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Results from the analysis on Dec 19, 2026')).toBeVisible()
    expect(screen.getByText('2 groups not analyzed yet. Nothing is sent to demo until you choose.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Discard' })).toBeVisible()
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since, classification_prompt: prompt },
    ])

    fireEvent.click(screen.getByRole('button', { name: 'Analyze new merchants' }))
    await waitFor(() => expect(actions).toEqual([{
      action: 'start', analysis_key: 'restored-key', reanalyze: true, since, classification_prompt: prompt,
    }]))
    await waitFor(() => expect(screen.queryByText(/not analyzed yet/)).toBeNull())
    expect(bodies.at(-1)).toEqual({
      scope: 'organize', dry_run: true, reanalyze: true, since, classification_prompt: prompt,
    })
    expect(screen.getByRole('button', { name: 'Discard' })).toBeVisible()
  })

  it('returns to the ordinary preview after discarding the restored round', async () => {
    const bodies: Record<string, unknown>[] = []
    const actions: Record<string, unknown>[] = []
    let discarded = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        if (!body.reanalyze) {
          return HttpResponse.json(preview({
            groups: discarded ? [] : [baseGroup],
            analysis_round: discarded ? undefined : round(),
          }))
        }
        return HttpResponse.json(preview({
          groups: [changeExistingGroup], analysis_round: round(),
        }))
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        actions.push(body)
        discarded = true
        return HttpResponse.json({ data: round({ state: 'discarded', discarded_at: '2026-12-19T23:05:00Z' }) })
      }),
    )

    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(screen.getByText('Results from the analysis on Dec 19, 2026')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(actions).toEqual([{ action: 'discard', job_id: 77 }]))
    expect(await screen.findByText('Analysis discarded.')).toBeVisible()
    await waitFor(() => expect(screen.queryByText(/Results from the analysis on/)).toBeNull())
    expect(screen.queryByText(/AI would change existing categories/)).toBeNull()
    expect(bodies.at(-1)).toEqual({ scope: 'organize', dry_run: true })
  })
})
