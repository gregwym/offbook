import { expect, test, type Locator, type Page, type Route } from '@playwright/test'

// #977: a pending uncategorized purchase explains that the bank has not
// posted it yet, can be left unchecked while other groups apply, keeps the
// existing transaction row category editor, and returns as a category choice
// once posted after a review-only acknowledgement. Synthetic data only; every
// API call is intercepted, so desktop and mobile layouts run without a model
// request or production data.

const now = '2026-07-01T00:00:00Z'
const categories = [
  { id: 5, parent_id: null, name: 'Dining', slug: 'dining', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
  { id: 6, parent_id: null, name: 'Groceries', slug: 'groceries', icon: null, color: null, is_system: true, created_at: now, updated_at: now },
]
const account = {
  id: 1, user_id: 1, name: 'Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  primary_quote_asset_id: 1, balance: '1234.56', balance_complete: true, unpriced_assets: [], last_four: '1234',
  plaid_account_id: null, plaid_item_id: null, is_active: true, created_at: now, updated_at: now,
  last_sync_status: null, last_synced_at: null, last_sync_error: null, last_observed_at: null,
  last_observed_source: null, last_observed_balance: null, needs_attention: false,
}
const asset = { id: 1, symbol: 'USD', kind: 'fiat', display_name: 'US Dollar', quote_currency_asset_id: null, precision: 2, created_at: now, updated_at: now }
const row = (id: number, description: string, amount: string, merchant: string, extra: Record<string, unknown> = {}) => ({
  id, user_id: 1, account_id: 1, asset_id: 1, category_id: null, kind: 'flow', amount, description,
  description_clean: description, merchant_name: merchant, transaction_date: '2026-05-02', posted_date: '2026-05-02',
  source: 'plaid', external_id: null, plaid_transaction_id: null, categorization_method: null, is_transfer: false,
  transfer_pair_id: null, notes: null, reviewed_at: null, pending: false, tags: [], auto_tags: [], hidden_at: null,
  created_at: now, updated_at: now, ...extra,
})
const options = categories.map(c => ({ id: c.id, name: c.name, budget: 'No active budget', can_parent: true }))
const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

async function mockBase(page: Page, rows: Record<string, unknown>[], onApply: (body: Record<string, unknown>, route: Route) => Promise<void> | void) {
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
    if (path === '/transactions' && req.method() === 'GET') {
      const params = new URL(req.url()).searchParams
      const shown = params.get('reviewed') === 'false' ? rows.filter(r => !r.reviewed_at) : rows
      return json(route, { data: params.get('limit') === '1' ? shown.slice(0, 1) : shown, total: shown.length })
    }
    if (path.startsWith('/transactions/') && req.method() === 'PATCH') {
      const id = Number(path.split('/').pop())
      const body = JSON.parse(req.postData() || '{}') as { category_id?: number }
      const current = rows.find(r => r.id === id)
      if (current && body.category_id != null) {
        current.category_id = body.category_id
        current.categorization_method = 'manual'
      }
      return json(route, { data: current ?? {} })
    }
    if (path === '/categorization-rules/apply' && req.method() === 'POST') {
      return onApply(JSON.parse(req.postData() || '{}') as Record<string, unknown>, route)
    }
    if (req.method() === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
}

async function expectDialogFits(page: Page) {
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
}

async function expectUnclipped(page: Page, locator: Locator) {
  await expect(locator).toBeVisible()
  const read = await locator.evaluate(el => {
    const rect = el.getBoundingClientRect()
    return {
      scrollWidth: el.scrollWidth, clientWidth: el.clientWidth,
      scrollHeight: el.scrollHeight, clientHeight: el.clientHeight,
      left: rect.left, right: rect.right, top: rect.top, bottom: rect.bottom,
      vw: window.innerWidth, vh: window.innerHeight,
    }
  })
  expect(read.scrollWidth, 'text is not clipped horizontally').toBeLessThanOrEqual(read.clientWidth + 1)
  expect(read.scrollHeight, 'text is not clipped vertically').toBeLessThanOrEqual(read.clientHeight + 1)
  expect(read.left, 'left edge on screen').toBeGreaterThanOrEqual(-1)
  expect(read.right, 'right edge on screen').toBeLessThanOrEqual(read.vw + 1)
}

async function expectReachable(page: Page, locator: Locator) {
  await expect(locator).toBeVisible()
  const box = await locator.boundingBox()
  expect(box, 'element rendered').not.toBeNull()
  const vw = page.viewportSize()!.width
  const vh = page.viewportSize()!.height
  expect(box!.x, 'left edge on screen').toBeGreaterThanOrEqual(-1)
  expect(box!.x + box!.width, 'right edge on screen').toBeLessThanOrEqual(vw + 1)
  expect(box!.y, 'top edge on screen').toBeGreaterThanOrEqual(-1)
  expect(box!.y + box!.height, 'bottom edge on screen').toBeLessThanOrEqual(vh + 1)
}

const reviewBase = {
  account_id: 1, source: 'plaid', direction: 'debit', symbol: 'USD', from: 'Uncategorized', from_id: 0,
  to: 'Uncategorized', budget_from: 'No active budget', budget_to: 'No active budget', marks_reviewed: true,
  changes_category: false, changes_tags: false, review: true, no_suggestion: true, sample: '2026-05-02 · -23 USD',
}

test.describe('organize pending category (#977)', () => {
  test('explains the pending wait, continues without ticking, keeps the row editor and fits every screen', async ({ page }) => {
    const applyBodies: Record<string, unknown>[] = []
    const manualBodies: unknown[] = []
    const errors: string[] = []
    page.on('console', message => { if (message.type() === 'error') errors.push(message.text()) })
    page.on('pageerror', error => errors.push(String(error)))
    const rows = [
      row(1, 'CORNER MARKET', '-18', 'Corner Market'),
      row(71, 'ALDER FERRY', '-23', 'Alder Ferry', { pending: true }),
      row(72, 'WILLOW SPLIT', '-10', 'Willow Split', { category_id: 6, categorization_method: 'plaid_default' }),
    ]
    const groups = [
      { ...reviewBase, key: 'ready', merchant: 'CORNER MARKET', count: 1, unreviewed: 1, amount: '-18', to: 'Dining',
        changes_category: true, marks_reviewed: true, review: false, no_suggestion: false, reason: 'Bank mapping', evidence: 'FOOD_AND_DRINK HIGH' },
      { ...reviewBase, key: 'waiting', merchant: 'ALDER FERRY', count: 1, unreviewed: 1, amount: '-23',
        review_only: true, status: 'Pending', reason: 'Pending · waiting for the bank to post; not sent for analysis while pending; marks reviewed only' },
      { ...reviewBase, key: 'split', merchant: 'WILLOW SPLIT', count: 1, unreviewed: 1, amount: '-10', from: 'Groceries', from_id: 6,
        to: 'Groceries', review_only: true, status: 'Split', reason: 'Split · marks reviewed only' },
    ]
    await mockBase(page, rows, async (body, route) => {
      applyBodies.push(body)
      if (body.dry_run) {
        return json(route, { data: { scanned: 3, updated: 1, recategorized: 1, marked_reviewed: 1, skipped_manual: 0,
          dry_run: true, inbox: { total: 3 }, pending_patterns: 0, groups, options } })
      }
      rows[0].reviewed_at = '2026-05-03T12:00:00Z'
      return json(route, { data: { scanned: 3, updated: 1, recategorized: 1, marked_reviewed: 1, skipped_manual: 0, dry_run: false, run_id: 21 } })
    })
    page.on('request', request => {
      if (request.method() === 'PATCH' && request.url().includes('/api/v1/transactions/71')) {
        manualBodies.push(JSON.parse(request.postData() || '{}'))
      }
    })

    await page.goto('/transactions')
    await page.getByRole('button', { name: 'Organize transactions' }).click()
    await expect(page.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
    const dialog = page.getByLabel('Organize transactions')
    expect(applyBodies[0]).toEqual({ scope: 'organize', dry_run: true })

    await expect(dialog.getByText('Needs your choice · 2 transactions')).toBeVisible()
    await expect(dialog.getByText('Ready · 1 transaction')).toBeVisible()
    const waitingBox = dialog.getByRole('checkbox', { name: 'ALDER FERRY · 1 out' })
    const splitBox = dialog.getByRole('checkbox', { name: 'WILLOW SPLIT · 1 out' })
    await expect(waitingBox).not.toBeChecked()
    await expect(splitBox).not.toBeChecked()
    await expect(dialog.getByRole('button', { name: 'Category for ALDER FERRY' })).toHaveCount(0)
    await expect(dialog.getByText('Split · Marks reviewed only. Keeps the current category and splits.')).toBeVisible()
    await expect(dialog.getByText('Pending · waiting for the bank to post.')).toBeVisible()
    const explanation = dialog.getByText(/Leave it unchecked and keep organizing other transactions; you do not need to mark it reviewed\./)
    await expect(explanation).toContainText('To set a category now, close this and choose one on the transaction; it carries over when it posts.')
    await expect(dialog.getByText(/This is not an analysis failure\. Pending purchases are not sent for category suggestions until they post\./)).toBeVisible()
    await expectUnclipped(page, explanation)
    await expectUnclipped(page, dialog.getByText('Pending · waiting for the bank to post.'))
    await expectReachable(page, waitingBox)
    const continueButton = dialog.getByRole('button', { name: 'Continue' })
    await expect(continueButton).toBeEnabled()
    await expectReachable(page, continueButton)
    await expectDialogFits(page)

    // Applying the ready group needs no tick on the pending or split rows.
    await continueButton.click()
    await expect(dialog.getByText('Uncategorized → Dining')).toBeVisible()
    await expect(dialog.getByText('2 transactions still need review')).toBeVisible()
    await expectDialogFits(page)
    const applyButton = dialog.getByRole('button', { name: 'Apply to 1 transaction' })
    await expectReachable(page, applyButton)
    await applyButton.click()
    await expect(dialog.getByRole('status')).toContainText('1 changed category')
    await expect(dialog.getByRole('status')).toContainText('2 transactions still need review')
    expect(applyBodies[1]).toEqual({ scope: 'organize', selected: ['ready'], choices: {} })

    // The existing transaction row editor stays the manual category path while pending.
    await dialog.getByRole('button', { name: 'Close' }).click()
    // #1031: the remaining count from the Organize preview matches the Needs
    // review page count after the selected group has settled its review.
    await expect(page.getByRole('button', { name: /Needs review/ }).first()).toContainText('· 2')
    const rowPicker = page.getByRole('button', { name: 'Category for ALDER FERRY' }).locator('visible=true')
    await expect(rowPicker).toBeVisible()
    await rowPicker.click()
    await page.getByRole('combobox', { name: 'Search categories' }).fill('Dining')
    await page.getByRole('listbox', { name: 'Category for ALDER FERRY' }).getByRole('option', { name: 'Dining', exact: true }).click()
    await expect.poll(() => manualBodies).toEqual([{ category_id: 5 }])
    await expect(rowPicker).toContainText('Dining')
    await expect(rowPicker).toBeFocused()
    await expect(page.getByText('pending', { exact: true }).first()).toBeVisible()
    expect(errors).toEqual([])
  })

  test('shows a posted acknowledgement as a category decision and applies the chosen category', async ({ page }) => {
    const applyBodies: Record<string, unknown>[] = []
    const errors: string[] = []
    page.on('console', message => { if (message.type() === 'error') errors.push(message.text()) })
    page.on('pageerror', error => errors.push(String(error)))
    const rows = [row(71, 'ALDER FERRY', '-24', 'Alder Ferry', { reviewed_at: '2026-05-03T12:00:00Z' })]
    const groups = [{
      ...reviewBase, key: 'reopened', merchant: 'ALDER FERRY', count: 1, unreviewed: 0, amount: '-24',
      sample: '2026-05-04 · -24 USD', marks_reviewed: false, reason: 'Posted · choose a category',
    }]
    await mockBase(page, rows, async (body, route) => {
      applyBodies.push(body)
      if (body.dry_run) {
        return json(route, { data: { scanned: 1, updated: 0, recategorized: 0, skipped_manual: 0,
          dry_run: true, inbox: { total: 0 }, pending_patterns: 0, groups, options } })
      }
      return json(route, { data: { scanned: 1, updated: 1, recategorized: 1, marked_reviewed: 0, skipped_manual: 0, dry_run: false, run_id: 22 } })
    })

    await page.goto('/transactions')
    await page.getByRole('button', { name: 'Organize transactions' }).click()
    await expect(page.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
    const dialog = page.getByLabel('Organize transactions')
    await expect(dialog.getByText('Needs your choice · 1 transaction')).toBeVisible()
    const reason = dialog.getByText('Posted · choose a category')
    await expect(reason).toBeVisible()
    await expectUnclipped(page, reason)
    await expect(dialog.getByRole('checkbox', { name: 'ALDER FERRY · 1 out' })).toHaveCount(0)
    const picker = dialog.getByRole('button', { name: 'Category for ALDER FERRY' })
    await expectReachable(page, picker)
    await expectDialogFits(page)
    await picker.click()
    await dialog.getByRole('option', { name: 'Dining', exact: true }).click()
    await expect(picker).toContainText('Dining')
    await expect(dialog.getByRole('checkbox', { name: 'ALDER FERRY · 1 out' })).toBeChecked()
    const continueButton = dialog.getByRole('button', { name: 'Continue' })
    await expect(continueButton).toBeEnabled()
    await expectReachable(page, continueButton)
    await continueButton.click()
    await expect(dialog.getByText('Uncategorized → Dining')).toBeVisible()
    await expect(dialog.getByText('Nothing left to review')).toBeVisible()
    await expectDialogFits(page)
    const applyButton = dialog.getByRole('button', { name: 'Apply to 1 transaction' })
    await expectReachable(page, applyButton)
    await applyButton.click()
    await expect(dialog.getByRole('status')).toContainText('1 changed category')
    expect(applyBodies[1]).toEqual({ scope: 'organize', selected: ['reopened'], choices: { reopened: 5 } })
    expect(errors).toEqual([])
  })
})
