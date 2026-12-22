import { expect, test, type Page, type Route } from '@playwright/test'

// #1042: the owner's category is final and choices are never lost. One category
// is deleted elsewhere before applying: that group is named, everything else is
// saved, and the choices survive a page reload. Synthetic data only; the API is
// intercepted, so no provider call or production ledger is involved.

const now = '2026-07-01T00:00:00Z'
const categories = [
  { id: 5, parent_id: null, name: 'Dining', slug: 'dining', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
  { id: 6, parent_id: null, name: 'Rewards', slug: 'rewards', icon: null, color: null, is_system: false, created_at: now, updated_at: now },
]
const account = {
  id: 1, user_id: 1, name: 'Brokerage', institution_slug: 'manual', account_type: 'brokerage', currency: 'USD',
  primary_quote_asset_id: 1, balance: '1234.56', balance_complete: true, unpriced_assets: [], last_four: '1234',
  plaid_account_id: null, plaid_item_id: null, is_active: true, created_at: now, updated_at: now,
  last_sync_status: null, last_synced_at: null, last_sync_error: null, last_observed_at: null,
  last_observed_source: null, last_observed_balance: null, needs_attention: false,
}
const options = categories.map(c => ({ id: c.id, name: c.name, budget: 'No active budget', can_parent: true }))
const group = (id: number, key: string, merchant: string, amount: string, extra: Record<string, unknown> = {}) => ({
  key, merchant, count: 1, unreviewed: 1, account_id: 1, source: 'plaid', direction: 'debit', amount, symbol: 'USD',
  sample: `2026-05-02 · ${amount} USD`, from: 'Uncategorized', from_id: 0, to: 'Uncategorized', review: true, no_suggestion: true,
  budget_from: 'No active budget', budget_to: 'No active budget', marks_reviewed: true, changes_tags: false,
  changes_category: false, reason: 'No reliable match',
  transactions: [{ id, date: '2026-05-02', name: merchant, bank_description: merchant, amount, currency: 'USD', account_id: 1 }],
  ...extra,
})
const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

async function mock(page: Page, applies: Record<string, unknown>[]) {
  let groups = [
    group(1, 'rebate', 'SUBSCRIPTION REBATE', '4', { direction: 'credit', to: 'Rewards', to_id: 6, no_suggestion: false,
      changes_category: true, confidence: .9, reason: 'AI 90% · rebate' }),
    group(2, 'cafe', 'CORNER CAFE', '-12'),
    group(3, 'ferry', 'ALDER FERRY', '-23', { review_only: true, status: 'Pending', reason: 'Pending' }),
  ]
  await page.route('**/api/v1/**', async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    if (path === '/setup/status') return json(route, { data: { bootstrapped: true, signup_mode: 'invite_only' } })
    if (path === '/me') return json(route, { data: { id: 1, user_id: 1, email: 'synthetic@example.test' } })
    if (path === '/me/scope') return json(route, { data: { active: 'personal', available: ['personal'], household_id: null } })
    if (path === '/me/settings') return json(route, { data: { user_id: 1, auto_price_refresh: false } })
    if (path === '/ai/settings') return json(route, { data: { connections: [], use_cases: [] } })
    if (path === '/categories') return json(route, { data: categories, total: categories.length })
    if (path === '/accounts') return json(route, { data: [account], total: 1 })
    if (path === '/categorization-rules/apply-runs/latest') return json(route, { data: null })
    if (path === '/categorization-rules/apply' && req.method() === 'POST') {
      const body = JSON.parse(req.postData() || '{}') as Record<string, unknown>
      if (body.dry_run) {
        return json(route, { data: { dry_run: true, scanned: groups.length, updated: 0, skipped_manual: 0, pending_patterns: 0,
          inbox: { total: groups.length }, groups, options } })
      }
      applies.push(body)
      groups = groups.filter(g => g.key === 'cafe')
      return json(route, { data: { dry_run: false, scanned: 3, updated: 2, recategorized: 2, marked_reviewed: 2, skipped_manual: 0, run_id: 21,
        refused: [{ key: 'cafe', merchant: 'CORNER CAFE', reason: 'The chosen category no longer exists' }] } })
    }
    if (req.method() === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
}

test('keeps the owner\'s choices through a reload and a partly refused apply (#1042)', async ({ page }) => {
  const applies: Record<string, unknown>[] = []
  const errors: string[] = []
  page.on('console', message => { if (message.type() === 'error') errors.push(message.text()) })
  page.on('pageerror', error => errors.push(String(error)))
  await mock(page, applies)
  const dialog = page.getByLabel('Organize transactions')
  const picker = (merchant: string) => dialog.getByRole('button', { name: `Category for ${merchant}` })
  const choose = async (merchant: string) => {
    await picker(merchant).click()
    await page.getByRole('listbox', { name: `Category for ${merchant}` }).getByRole('option', { name: 'Dining', exact: true }).click()
    await expect(picker(merchant)).toContainText('Dining')
  }

  await page.goto('/transactions')
  await page.getByRole('button', { name: 'Organize transactions' }).click()
  await dialog.getByRole('checkbox', { name: 'Select SUBSCRIPTION REBATE' }).check()
  await choose('CORNER CAFE')
  await choose('ALDER FERRY')

  await page.reload()
  await page.getByRole('button', { name: 'Organize transactions' }).click()
  await expect(picker('CORNER CAFE')).toContainText('Dining')
  await expect(picker('ALDER FERRY')).toContainText('Dining')
  for (const merchant of ['SUBSCRIPTION REBATE', 'CORNER CAFE', 'ALDER FERRY']) {
    await expect(dialog.getByRole('checkbox', { name: `Select ${merchant}` })).toBeChecked()
  }

  await dialog.getByRole('button', { name: 'Continue' }).click()
  await dialog.getByRole('button', { name: 'Apply to 3 transactions' }).click()
  const alert = dialog.getByRole('alert')
  await expect(alert).toContainText('1 group could not be saved. Everything else was.')
  await expect(alert).toContainText('CORNER CAFE: The chosen category no longer exists')
  expect(applies).toHaveLength(1)
  expect(applies[0].choices).toEqual({ cafe: 5, ferry: 5 })
  expect([...applies[0].selected as string[]].sort()).toEqual(['cafe', 'ferry', 'rebate'])

  await alert.getByRole('button', { name: 'Review these' }).click()
  await expect(picker('CORNER CAFE')).toContainText('Dining')
  await expect(picker('SUBSCRIPTION REBATE')).toHaveCount(0)
  const width = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(width).toBeLessThanOrEqual(1)
  expect(errors).toEqual([])
})
