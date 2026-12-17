import { expect, test, type Page, type Route } from '@playwright/test'

// #975: a repeat merchant whose prior reviewed AI expense agrees gets an
// unchecked, explained suggestion in Organize -> Review; a conflicting old
// history shows its short reason without opening Details. Synthetic data only.
// The API is intercepted, so this checks the real frontend at desktop and
// narrow viewports without any provider call or production data.

const now = '2026-07-01T00:00:00Z'
const categories = [
  { id: 1, parent_id: null, name: 'Food & Dining', slug: 'food-and-dining', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
  { id: 2, parent_id: 1, name: 'Groceries', slug: 'groceries', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
  { id: 17, parent_id: null, name: 'Subscriptions', slug: 'subscriptions', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
  { id: 11, parent_id: null, name: 'Shopping', slug: 'shopping', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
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
  transfer_pair_id: null, notes: null, reviewed_at: null, created_at: now, updated_at: now,
})
const rows = [row(1, 'VAULT LEDGER', '-17', 'Vault Ledger'), row(2, 'DOUBT LEDGER', '-18', 'Doubt Ledger'), row(3, 'MARKET ONE', '-21', 'Market One')]
const base = {
  account_id: 1, source: 'plaid', direction: 'debit', symbol: 'USD', from: 'Uncategorized', from_id: 0,
  to: 'Uncategorized', budget_from: 'No active budget', budget_to: 'No active budget', marks_reviewed: true,
  changes_category: false, changes_tags: false, review: true, no_suggestion: true,
  evidence: 'GENERAL_SERVICES_OTHER_GENERAL_SERVICES LOW',
}
const groups = [
  { ...base, key: 'vault', merchant: 'Vault Ledger', count: 1, unreviewed: 1, amount: '-17', to: 'Subscriptions',
    changes_category: true, no_suggestion: false, review: true, reason: 'Based on 1 earlier reviewed purchase', sample: '2026-05-02 · -17 USD' },
  { ...base, key: 'doubt', merchant: 'Doubt Ledger', count: 1, unreviewed: 1, amount: '-18', review: true,
    changes_category: false, no_suggestion: true, reason: 'Earlier reviewed purchases had different categories', sample: '2026-05-02 · -18 USD' },
  { ...base, key: 'market', merchant: 'Market One', count: 1, unreviewed: 1, amount: '-21', to: 'Groceries',
    changes_category: true, no_suggestion: false, review: false, reason: 'Bank mapping', evidence: 'FOOD_AND_DRINK_GROCERIES HIGH', sample: '2026-05-03 · -21 USD' },
]
const options = categories.map(c => ({ id: c.id, name: c.name, budget: 'No active budget', can_parent: !c.parent_id }))
const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

async function mockAPI(page: Page, applyBodies: unknown[]) {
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
    if (path === '/assets') return json(route, { data: [asset], total: 1 })
    if (path === '/categorization-rules') return json(route, { data: [], total: 0 })
    if (path === '/transactions/tags') return json(route, { data: [], total: 0 })
    if (path === '/transfers/candidates') return json(route, { data: [], total: 0 })
    if (path === '/categorization-verdicts') return json(route, { data: [], total: 0 })
    if (path === '/categorization-rules/apply-runs/latest') return json(route, { data: null })
    if (path === '/transactions') return json(route, { data: rows, total: rows.length })
    if (path === '/categorization-rules/apply' && req.method() === 'POST') {
      const body = JSON.parse(req.postData() || '{}')
      applyBodies.push(body)
      if (body.dry_run) {
        return json(route, { data: { scanned: 5, updated: 2, recategorized: 2, marked_reviewed: 2, skipped_manual: 0,
          dry_run: true, inbox: { total: 3 }, pending_patterns: 0, groups, options } })
      }
      return json(route, { data: { scanned: 5, updated: 2, recategorized: 2, marked_reviewed: 2, skipped_manual: 0, dry_run: false, run_id: 7 } })
    }
    if (req.method() === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
}

test.describe('organize repeat-merchant history suggestion (#975)', () => {
  test('shows source and blank reason, checks and changes, with no review overflow', async ({ page }) => {
    const applyBodies: unknown[] = []
    const errors: string[] = []
    page.on('console', message => { if (message.type() === 'error') errors.push(message.text()) })
    page.on('pageerror', error => errors.push(String(error)))
    await mockAPI(page, applyBodies)
    await page.goto('/transactions')
    await page.getByRole('button', { name: 'Organize transactions' }).click()
    await expect(page.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
    const dialog = page.getByLabel('Organize transactions')
    const box = dialog.getByRole('checkbox', { name: 'Vault Ledger · 1 out' })
    const picker = dialog.getByRole('button', { name: 'Category for Vault Ledger' })
    await expect(box).not.toBeChecked()
    await expect(picker).toContainText('Suggested · Subscriptions')
    await expect(dialog.getByText('Based on 1 earlier reviewed purchase')).toBeVisible()
    await expect(dialog.getByText('Earlier reviewed purchases had different categories')).toBeVisible()
    const overflow = await page.evaluate(() => {
      const root = document.documentElement
      const modal = document.querySelector('[aria-label="Organize transactions"]')
      const scroller = modal?.querySelector('.overflow-y-auto')
      const widths = modal ? [...modal.querySelectorAll('*')].map(el => el.getBoundingClientRect()) : []
      const vw = window.innerWidth
      return {
        page: root.scrollWidth > root.clientWidth + 1,
        modal: modal ? modal.scrollWidth > modal.clientWidth + 1 : true,
        scroller: scroller ? scroller.scrollWidth > scroller.clientWidth + 1 : true,
        outside: widths.some(rect => rect.width > 0 && (rect.right > vw + 1 || rect.left < -1)),
      }
    })
    expect(overflow).toEqual({ page: false, modal: false, scroller: false, outside: false })
    await picker.click()
    await dialog.getByRole('option', { name: 'Shopping', exact: true }).click()
    await expect(picker).toContainText('Shopping')
    await expect(box).toBeChecked()
    await picker.click()
    await dialog.getByRole('option', { name: 'Suggested · Subscriptions', exact: true }).click()
    await expect(picker).toContainText('Suggested · Subscriptions')
    await box.uncheck()
    await expect(box).not.toBeChecked()
    await box.check()
    await dialog.getByRole('button', { name: 'Continue' }).click()
    await expect(dialog.getByText('Uncategorized → Subscriptions')).toBeVisible()
    await dialog.getByRole('button', { name: 'Apply to 2 transactions' }).click()
    await expect(dialog.getByRole('status')).toContainText('2 changed category')
    expect(applyBodies[0]).toEqual({ scope: 'organize', dry_run: true })
    // The ready bank row stays selected as before; the history suggestion
    // joins the selection only because the owner ticked it.
    expect(applyBodies[1]).toEqual({ scope: 'organize', selected: ['vault', 'market'], choices: {} })
    expect(errors).toEqual([])
  })
})
