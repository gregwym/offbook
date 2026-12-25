import { expect, test, type Page, type Route } from '@playwright/test'

// Organize, from suggestions to undo (ADR 0043). The API is a small stateful
// stand-in with synthetic data, so no model is asked and no ledger is needed.

const now = '2026-07-01T00:00:00Z'
const categories = [
  { id: 5, parent_id: null, name: 'Dining' },
  { id: 6, parent_id: null, name: 'Travel' },
  { id: 7, parent_id: 6, name: 'Hotels' },
].map(c => ({ ...c, slug: c.name.toLowerCase(), icon: null, color: null, is_system: true, created_at: now, updated_at: now }))
const account = {
  id: 1, user_id: 1, name: 'Everyday checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  primary_quote_asset_id: 1, balance: '1234.56', balance_complete: true, unpriced_assets: [], last_four: '1234',
  plaid_account_id: null, plaid_item_id: null, is_active: true, created_at: now, updated_at: now,
  last_sync_status: null, last_synced_at: null, last_sync_error: null, last_observed_at: null,
  last_observed_source: null, last_observed_balance: null, needs_attention: false,
}
const entries = (merchant: string, ids: number[], amount: string) => ids.map(id => ({
  id, date: '2026-05-02', name: merchant, bank_description: `POS ${merchant.toUpperCase()} #${id} SPRINGFIELD`, amount, currency: 'USD',
  account_id: 1, category_id: null, unsettled: true,
}))
const group = (merchant: string, ids: number[], amount: string, more: Record<string, unknown> = {}) => ({
  key: merchant.toLowerCase(), merchant, direction: 'debit', from_id: 0, ready: false, transactions: entries(merchant, ids, amount), ...more,
})
type Decision = { key: string, transaction_ids: number[], category_id?: number, new?: { name: string } }

async function serve(page: Page) {
  const applied: Decision[][] = []
  let groups = [
    group('Corner Cafe', [1, 2], '-12', { suggestion: { category_id: 5 }, source: 'history', reason: 'You filed 3 earlier purchases here', ready: true }),
    group('Grand Meridian International Hotel and Conference Center', [3], '-420', { source: 'ai', reason: 'AI did not suggest a category' }),
    group('Happy Paws', [4], '-65', { suggestion: { new: { name: 'Pets' } }, source: 'ai', confidence: .93, reason: 'A veterinary clinic', ready: true }),
  ]
  let suggestions = [
    { action: 'rename', category_id: 6, proposed_name: 'Trips', before: 'Travel', after: 'Trips', reason: 'Shorter', usage: { transactions: 12 } },
    { action: 'rename', category_id: 5, proposed_name: 'Food', before: 'Dining', after: 'Food', reason: 'Shorter', usage: { transactions: 9 } },
  ]
  const reply = (route: Route, data: unknown) => route.fulfill({ contentType: 'application/json', body: JSON.stringify(data) })
  await page.route('**/api/v1/**', async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    const fixed: Record<string, unknown> = {
      '/setup/status': { bootstrapped: true, signup_mode: 'invite_only' },
      '/me': { id: 1, user_id: 1, email: 'synthetic@example.test', is_admin: true },
      '/me/scope': { active: 'personal', available: ['personal'], household_id: null },
      '/me/settings': { user_id: 1, auto_price_refresh: false },
      '/ai/settings': { connections: [], use_cases: [] },
      '/categories': categories, '/accounts': [account],
      '/changes/runs': [], '/changes/21/undo': { restored: 3, kept: 0, kept_categories: 0 },
    }
    if (path in fixed) return reply(route, { data: fixed[path], total: 1 })
    if (path === '/organize') {
      return reply(route, { data: {
        groups, unsettled: groups.flatMap(g => g.transactions).length, pending: 0, model: 'openai / demo', preferences: '', rules: 'Sort these.', run: null, suggestions,
        options: categories.map(c => ({ id: c.id, name: c.name, parent_id: c.parent_id ?? undefined, can_parent: !c.parent_id, budget: '' })),
      } })
    }
    if (path === '/organize/suggestions/dismiss') {
      const { category_id } = JSON.parse(req.postData()!) as { category_id: number }
      suggestions = suggestions.filter(s => s.category_id !== category_id)
      return reply(route, { data: null })
    }
    if (path === '/organize/apply') {
      const { decisions } = JSON.parse(req.postData()!) as { decisions: Decision[] }
      applied.push(decisions)
      groups = groups.filter(g => g.key.startsWith('grand'))
      return reply(route, { data: { receipt_id: 21, updated: 3, refused: [{ key: groups[0].key, reason: 'That category no longer exists.' }] } })
    }
    return reply(route, { data: req.method() === 'GET' ? [] : {}, total: 0 })
  })
  return applied
}

async function expectFits(page: Page) {
  const outside = await page.evaluate(() => [...document.querySelectorAll('[aria-label="Organize transactions"] *')]
    .filter(el => { const r = el.getBoundingClientRect(); return r.width > 0 && (r.right > innerWidth + 1 || r.left < -1) }).length)
  expect(outside, 'elements outside the screen').toBe(0)
}

test('choices survive a reload, everything possible is saved, and it can be undone', async ({ page }) => {
  const errors: string[] = []
  page.on('console', message => { if (message.type() === 'error') errors.push(message.text()) })
  page.on('pageerror', error => errors.push(String(error)))
  const applied = await serve(page)
  const dialog = page.getByRole('dialog', { name: 'Organize transactions' })
  const next = dialog.getByRole('button', { name: 'Continue' })
  const hotel = dialog.getByRole('button', { name: /^Category for Grand Meridian/ })
  const open = async () => page.getByRole('button', { name: 'Organize transactions' }).click()

  await page.goto('/transactions')
  await open()
  await expect(dialog.getByRole('heading', { name: 'Confirm new categories' })).toBeVisible()
  await expectFits(page)
  await dialog.getByRole('button', { name: 'Preferences' }).click()
  await dialog.getByText('What the AI is told every time').click()
  await expect(dialog.getByText('Sort these.')).toBeVisible()
  await expectFits(page)
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await dialog.getByRole('button', { name: 'Dismiss' }).first().click()
  await expect(dialog.getByText(/Rename Travel/)).toHaveCount(0)
  await next.click()
  await expect(dialog.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
  await expect(dialog.getByText(/Rename/)).toHaveCount(0)
  await expect(dialog.getByText('AI 93%')).toBeVisible()
  await hotel.click()
  await page.getByRole('listbox').getByRole('option', { name: /Hotels/ }).click()
  await expect(hotel).toContainText('Hotels')
  await dialog.getByRole('button', { name: 'Show transactions for Corner Cafe' }).click()
  await dialog.getByRole('checkbox', { name: 'Select Corner Cafe 2' }).uncheck()
  await expectFits(page)

  await page.reload()
  await open()
  await expect(dialog.getByText(/Rename Dining/)).toBeVisible()
  await expect(dialog.getByText(/Rename Travel/)).toHaveCount(0)
  await next.click()
  await expect(hotel).toContainText('Hotels')
  await expect(dialog.getByText('3 merchants · 3 transactions selected')).toBeVisible()
  await next.click()
  await expect(dialog.getByText('Uncategorized → Travel › Hotels')).toBeVisible()
  await expect(dialog.getByText('1 transaction left to organize')).toBeVisible()
  await expectFits(page)
  await dialog.getByRole('button', { name: 'Apply to 3 transactions' }).click()
  await expect(dialog.getByRole('alert')).toContainText('Conference Center: That category no longer exists.')
  expect(applied).toHaveLength(1)
  expect(applied[0].map(d => [d.transaction_ids, d.category_id ?? d.new?.name]).sort()).toEqual([[[1], 5], [[3], 7], [[4], 'Pets']])

  await dialog.getByRole('button', { name: 'Review the rest' }).click()
  await expect(hotel).toContainText('Hotels')
  await expect(dialog.getByRole('button', { name: 'Category for Corner Cafe' })).toHaveCount(0)
  // One short row: the list is taller than the table and must not be cut off.
  await hotel.click()
  await expect(page.getByRole('listbox')).toBeInViewport({ ratio: 0.99 })
  await page.keyboard.press('Escape')
  expect(errors).toEqual([])
})
