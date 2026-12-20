import { expect, test, type Page, type Route } from '@playwright/test'

// #1031 batch 3: a completed full re-analysis stays visible after closing and
// reopening Organize. The owner restores the round's since and prompt
// automatically, sees its proposals again (including the grouped changes to
// existing categories), and keeps Discard available. Synthetic data only; the
// API is intercepted so no provider call or production ledger is involved.

const now = '2026-07-01T00:00:00Z'
const since = '2026-12-19T21:30:00Z'
const prompt = 'Default classification guidance.'
const categories = [
  { id: 6, parent_id: null, name: 'Groceries', slug: 'groceries', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
  { id: 5, parent_id: null, name: 'Dining', slug: 'dining', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
]
const account = {
  id: 1, user_id: 1, name: 'Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  primary_quote_asset_id: 1, balance: '1234.56', balance_complete: true, unpriced_assets: [], last_four: '1234',
  plaid_account_id: null, plaid_item_id: null, is_active: true, created_at: now, updated_at: now,
  last_sync_status: null, last_synced_at: null, last_sync_error: null, last_observed_at: null,
  last_observed_source: null, last_observed_balance: null, needs_attention: false,
}
const asset = { id: 1, symbol: 'USD', kind: 'fiat', display_name: 'US Dollar', quote_currency_asset_id: null, precision: 2, created_at: now, updated_at: now }
const row = (id: number, description: string, amount: string, merchant: string) => ({
  id, user_id: 1, account_id: 1, asset_id: 1, category_id: null, kind: 'flow', amount, description,
  description_clean: description, merchant_name: merchant, transaction_date: '2026-05-02', posted_date: '2026-05-02',
  source: 'plaid', external_id: null, plaid_transaction_id: null, categorization_method: null, is_transfer: false,
  transfer_pair_id: null, notes: null, reviewed_at: null, pending: false, tags: [], auto_tags: [], hidden_at: null,
  created_at: now, updated_at: now,
})
const rows = [
  row(1, 'STORE', '-40', 'Store'),
  row(2, 'CAFE', '-20', 'Cafe'),
  row(3, 'KIOSK', '-8', 'Kiosk'),
]
const options = categories.map(c => ({ id: c.id, name: c.name, budget: 'No active budget', can_parent: true }))
const baseGroup = {
  key: 'base', merchant: 'Base', count: 1, unreviewed: 1, account_id: 1, source: 'plaid', direction: 'debit',
  amount: '-5', symbol: 'USD', sample: '2026-05-02 · -5 USD', from: 'Uncategorized', from_id: 0, to: 'Groceries',
  budget_from: 'No active budget', budget_to: 'No active budget', marks_reviewed: true, changes_tags: false,
  changes_category: true, review: false, reason: 'Bank mapping',
}
const newCategoryGroup = {
  ...baseGroup, key: 'coffee', merchant: 'Cafe', count: 2, unreviewed: 2, create: true, reliable: true,
  review: true, parent: 'Dining', to: 'Coffee', changes_category: true, reason: 'AI 95% · coffee shop',
}
const changeExistingGroup = {
  ...baseGroup, key: 'store', merchant: 'Store', count: 4, unreviewed: 0, from: 'Dining', from_id: 5,
  to: 'Groceries', create: false, review: true, changes_category: true,
  reason: 'AI suggests Groceries instead of Dining · 91% · weekly food',
}
const reviewGroup = {
  ...baseGroup, key: 'kiosk', merchant: 'Kiosk', count: 1, unreviewed: 1,
  from: 'Uncategorized', from_id: 0, to: 'Uncategorized', review: true, no_suggestion: true,
  changes_category: false, reason: 'No reliable match',
}
const reanalysisGroups = [newCategoryGroup, changeExistingGroup, reviewGroup]
const job = (state: 'completed' | 'discarded') => ({
  id: 101, state, reanalyze: true, since, classification_prompt: prompt,
  total_groups: 3, completed_groups: 3, remaining_groups: 0, failed_groups: 0,
  ...(state === 'discarded' ? { discarded_at: '2026-12-19T23:00:00Z' } : {}),
  created_at: since, updated_at: '2026-12-19T21:46:00Z',
})
const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

async function mockReanalysis(page: Page, state: {
  round?: ReturnType<typeof job>
  pending?: number
  analyzed?: boolean
  applyBodies: Record<string, unknown>[]
  analysisBodies: Record<string, unknown>[]
}) {
  await page.route('**/api/v1/**', async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    if (path === '/setup/status') return json(route, { data: { bootstrapped: true, signup_mode: 'invite_only' } })
    if (path === '/me') return json(route, { data: { id: 1, user_id: 1, email: 'synthetic@example.test', is_admin: true } })
    if (path === '/me/scope') return json(route, { data: { active: 'personal', available: ['personal'], household_id: null } })
    if (path === '/me/settings') return json(route, { data: { user_id: 1, auto_price_refresh: false } })
    if (path === '/ai/settings') return json(route, { data: { connections: [], use_cases: [] } })
    if (path === '/categories') return json(route, { data: categories, total: categories.length })
    if (path === '/accounts') return json(route, { data: [account], total: 1 })
    if (path === '/assets') return json(route, { data: [asset], total: 1 })
    if (path === '/categorization-rules') return json(route, { data: [], total: 0 })
    if (path === '/transactions/tags') return json(route, { data: [], total: 0 })
    if (path === '/categorization-verdicts') return json(route, { data: [], total: 0 })
    if (path === '/categorization-rules/apply-runs/latest') return json(route, { data: null })
    if (path === '/transactions' && req.method() === 'GET') {
      const params = new URL(req.url()).searchParams
      const shown = params.get('reviewed') === 'false' ? rows : rows
      return json(route, { data: params.get('limit') === '1' ? shown.slice(0, 1) : shown, total: shown.length })
    }
    if (path === '/categorization-rules/apply' && req.method() === 'POST') {
      const body = JSON.parse(req.postData() || '{}') as Record<string, unknown>
      state.applyBodies.push(body)
      const base = { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'openai / demo', options }
      if (body.reanalyze && !body.since) {
        return json(route, { data: {
          ...base, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 1,
          estimate: { patterns: 1, calls: 1, input_tokens: 500, output_tokens: 90, effort: 'none', usd: 0.01 },
          default_prompt: prompt, classification_prompt: body.classification_prompt ?? prompt,
        } })
      }
      if (body.reanalyze && body.since) {
        const waiting = (state.pending ?? 0) > 0 && !state.analyzed
        return json(route, { data: {
          ...base, reanalyze_since: since, analysis_key: waiting ? 'r-pending' : 'r-done',
          pending_patterns: waiting ? state.pending : 0, groups: reanalysisGroups,
          ...(state.round ? { analysis_round: state.round } : {}),
        } })
      }
      return json(route, { data: {
        ...base, pending_patterns: 0, groups: [],
        ...(state.round ? { analysis_round: state.round } : {}),
      } })
    }
    if (path === '/categorization-rules/analysis' && req.method() === 'POST') {
      const body = JSON.parse(req.postData() || '{}') as Record<string, unknown>
      state.analysisBodies.push(body)
      if (body.action === 'discard') {
        state.round = job('discarded')
        return json(route, { data: state.round })
      }
      if (body.action === 'start') {
        state.analyzed = true
        state.round = job('completed')
        return json(route, { data: state.round })
      }
      return json(route, { data: state.round ?? job('completed') })
    }
    if (req.method() === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
}

test.describe('organize completed re-analysis restore (#1031)', () => {
  test('keeps the round proposals after closing and reopening Organize', async ({ page }) => {
    const state: {
      round?: ReturnType<typeof job>
      applyBodies: Record<string, unknown>[]
      analysisBodies: Record<string, unknown>[]
    } = { applyBodies: [], analysisBodies: [] }
    const errors: string[] = []
    page.on('console', message => { if (message.type() === 'error') errors.push(message.text()) })
    page.on('pageerror', error => errors.push(String(error)))
    await mockReanalysis(page, state)

    await page.goto('/transactions')
    await page.getByRole('button', { name: 'Organize transactions' }).click()
    const dialog = page.getByLabel('Organize transactions')
    await expect(dialog.getByRole('button', { name: 'Re-analyze all merchants' })).toBeVisible()
    expect(state.applyBodies).toEqual([{ scope: 'organize', dry_run: true }])

    await dialog.getByRole('button', { name: 'Re-analyze all merchants' }).click()
    const panel = dialog.getByRole('region', { name: 'Re-analyze all merchants' })
    await expect(panel).toContainText('Estimate: 1 merchant · 1 AI call')
    await panel.getByRole('button', { name: 'Start' }).click()
    await expect(dialog.getByRole('heading', { name: 'Confirm new categories' })).toBeVisible()
    await dialog.getByRole('button', { name: 'Continue' }).click()
    await expect(dialog.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
    await expect(dialog.getByText('AI would change existing categories · 4 transactions')).toBeVisible()
    await expect(dialog.getByText('AI suggests Groceries instead of Dining · 91% · weekly food')).toBeVisible()
    expect(state.analysisBodies).toEqual([{ action: 'start', reanalyze: true, since, classification_prompt: prompt, analysis_key: 'r0' }])
    await expect(dialog.getByRole('button', { name: 'Discard' })).toBeVisible()

    await dialog.getByRole('button', { name: 'Close' }).click()
    await expect(dialog).toHaveCount(0)

    state.applyBodies.length = 0
    await page.getByRole('button', { name: 'Organize transactions' }).click()
    await expect(dialog.getByRole('heading', { name: 'Confirm new categories' })).toBeVisible()
    await expect(dialog.getByText('Results from the analysis on Dec 19, 2026')).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Discard' })).toBeVisible()
    expect(state.applyBodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since, classification_prompt: prompt },
    ])
    await dialog.getByRole('button', { name: 'Continue' }).click()
    await expect(dialog.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
    await expect(dialog.getByText('AI would change existing categories · 4 transactions')).toBeVisible()
    await expect(dialog.getByText('AI suggests Groceries instead of Dining · 91% · weekly food')).toBeVisible()
    await expect(dialog.getByRole('checkbox', { name: 'Store · 4 out' })).not.toBeChecked()
    expect(errors).toEqual([])
  })

  test('analyzes new pending merchants from the restored round view', async ({ page }) => {
    const state: {
      round?: ReturnType<typeof job>
      pending?: number
      analyzed?: boolean
      applyBodies: Record<string, unknown>[]
      analysisBodies: Record<string, unknown>[]
    } = { round: job('completed'), pending: 2, analyzed: false, applyBodies: [], analysisBodies: [] }
    const errors: string[] = []
    page.on('console', message => { if (message.type() === 'error') errors.push(message.text()) })
    page.on('pageerror', error => errors.push(String(error)))
    await mockReanalysis(page, state)

    await page.goto('/transactions')
    await page.getByRole('button', { name: 'Organize transactions' }).click()
    const dialog = page.getByLabel('Organize transactions')
    await expect(dialog.getByText('Results from the analysis on Dec 19, 2026')).toBeVisible()
    await expect(dialog.getByText('2 groups not analyzed yet. Nothing is sent to demo until you choose.')).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Discard' })).toBeVisible()
    expect(state.applyBodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since, classification_prompt: prompt },
    ])

    await dialog.getByRole('button', { name: 'Analyze new merchants' }).click()
    await expect.poll(() => state.analysisBodies).toEqual([{
      action: 'start', reanalyze: true, since, classification_prompt: prompt, analysis_key: 'r-pending',
    }])
    await expect(dialog.getByText(/not analyzed yet/)).toHaveCount(0)
    await expect(dialog.getByRole('button', { name: 'Discard' })).toBeVisible()
    expect(state.applyBodies.at(-1)).toEqual({
      scope: 'organize', dry_run: true, reanalyze: true, since, classification_prompt: prompt,
    })
    expect(errors).toEqual([])
  })
})
