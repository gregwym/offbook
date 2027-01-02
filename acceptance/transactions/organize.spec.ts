import { expect, test, type Page, type Route } from '@playwright/test'


async function showAllTime(page: Page) {
  await page.getByRole('button', { name: /^Transaction period: / }).click()
  await page.getByRole('dialog', { name: 'Transaction period' }).getByRole('button', { name: 'All time', exact: true }).click()
}

// Organize, from suggestions to undo (ADR 0043, ADR 0054). The API is a small stateful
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
  const settled = (merchant: string, ids: number[], amount: string, category_id: number) =>
    entries(merchant, ids, amount).map(t => ({ ...t, category_id, unsettled: false }))
  let suggestions = [
    { key: 'merge:6:7', version: 'shown', kind: 'merge', subject: 'Travel › Hotels', target: 'Travel', category_id: 7, target_id: 6, reason: 'Same meaning', count: 2, budgets: 2, budget_moves: [{ household: true, from: 'Travel › Hotels', to: 'Travel', added: true }, { from: 'Travel › Hotels', to: 'Travel' }, { to: 'Travel', existing: true }],
      impact: [{ from: 'Travel › Hotels', to: 'Travel', count: 2, totals: [{ currency: 'USD', amount: '-260' }] }],
      transactions: settled('Night Train and Sleeper Reservations Office', [11, 12], '-130', 7) },
    { key: 'file:x:5', version: 'shown', kind: 'file', subject: 'Harbor Fish Market and Seafood Restaurant of Springfield', target: 'Dining', reason: '8 of 11 transactions are there', count: 3,
      impact: [{ from: 'Travel', to: 'Dining', count: 2, totals: [{ currency: 'USD', amount: '-48.2' }] },
        { from: 'Uncategorized', to: 'Dining', count: 1, totals: [{ currency: 'CAD', amount: '-12' }] }],
      transactions: settled('Harbor Fish Market', [13, 14, 15], '-24.1', 6) },
    { key: 'rule:y:5', version: 'shown', kind: 'rule', subject: 'Noodle Bar', target: 'Dining', reason: 'You chose this 3 times by hand', count: 0,
      transactions: settled('Noodle Bar', [16, 17, 18], '-18', 5) },
    { key: 'unused:9', version: 'shown', kind: 'remove', subject: 'Hobbies', reason: 'Nothing is in it', count: 0, transactions: [] },
  ]
  const answered: string[] = []
  const reply = (route: Route, data: unknown) => route.fulfill({ contentType: 'application/json', body: JSON.stringify(data) })
  await page.route('**/api/v1/**', async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    const fixed: Record<string, unknown> = {
      '/setup/status': { bootstrapped: true, signup_mode: 'invite_only' },
      '/me': { id: 1, user_id: 1, email: 'synthetic@example.test', is_admin: true },
      '/me/scope': { active: 'personal', available: ['personal'], household_id: null },
      '/me/settings': { user_id: 1 },
      '/ai/settings': { connections: [], use_cases: [] },
      '/categories': categories, '/accounts': [account],
      '/changes/runs': [], '/changes/21/undo': { restored: 3, kept: 0, kept_categories: 0 },
      '/organize/suggestions': suggestions,
      '/accounts/1/source-records': [{
        id: 31, source: 'csv', source_key: 'line-2', origin: 'bank-export.csv', description: 'PAYMENT TO FABRIKAM', current: true,
        line: 2, booked_date: '2026-05-02', outcome: 'booked', transaction_id: 22,
      }],
    }
    if (path in fixed) return reply(route, { data: fixed[path], total: 1 })
    if (path === '/organize') {
      return reply(route, { data: {
        groups, unsettled: groups.flatMap(g => g.transactions).length, pending: 0, model: 'openai / demo', preferences: '', rules: 'Sort these.', run: null, suggestions,
        options: categories.map(c => ({ id: c.id, name: c.name, parent_id: c.parent_id ?? undefined, can_parent: !c.parent_id, budget: '' })),
      } })
    }
    if (path.startsWith('/organize/suggestions/')) {
      const { key, version } = JSON.parse(req.postData()!) as { key: string, version?: string }
      if (path.endsWith('apply')) expect(version).toBe('shown')
      answered.push(path.split('/').pop() + ' ' + key)
      suggestions = suggestions.filter(s => s.key !== key)
      return reply(route, { data: path.endsWith('apply') ? { receipt_id: 21, updated: 3 } : null })
    }
    if (path === '/organize/apply') {
      const { decisions } = JSON.parse(req.postData()!) as { decisions: Decision[] }
      applied.push(decisions)
      groups = groups.filter(g => g.key.startsWith('grand'))
      return reply(route, { data: { receipt_id: 21, updated: 3, refused: [{ key: groups[0].key, reason: 'That category no longer exists.' }] } })
    }
    return reply(route, { data: req.method() === 'GET' ? [] : {}, total: 0 })
  })
  return { applied, answered, groups }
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
  const { applied } = await serve(page)
  const dialog = page.getByRole('dialog', { name: 'Organize transactions' })
  const next = dialog.getByRole('button', { name: 'Continue' })
  const hotel = dialog.getByRole('button', { name: /^Category for Grand Meridian/ })
  const open = async () => page.getByRole('button', { name: /^Organize transactions/ }).click()

  await page.goto('/transactions')
  await showAllTime(page)
  await open()
  await expect(dialog.getByRole('heading', { name: 'Confirm new categories' })).toBeVisible()
  await expectFits(page)
  await dialog.getByRole('button', { name: 'Preferences' }).click()
  await dialog.getByText('What the AI is told every time').click()
  await expect(dialog.getByText('Sort these.')).toBeVisible()
  await expectFits(page)
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await next.click()
  await expect(dialog.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
  await expect(dialog.getByRole('article')).toHaveCount(0)
  await expect(dialog.getByText('AI 93%')).toBeVisible()
  await hotel.click()
  await page.getByRole('listbox').getByRole('option', { name: /Hotels/ }).click()
  await expect(hotel).toContainText('Hotels')
  await dialog.getByRole('button', { name: 'Show transactions for Corner Cafe' }).click()
  await dialog.getByRole('checkbox', { name: 'Select Corner Cafe 2' }).uncheck()
  await expectFits(page)

  await page.reload()
  await open()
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

test('every text is whole at each width, and the original records keep the choices', async ({ page }, testInfo) => {
  const { groups } = await serve(page)
  const long = 'PAYMENT TO FABRIKAM CARD-HOUSING Q1W2E3R4T5Y6U7I8O9P0A1S2D3F4G5H6J7K8L9 SPRINGFIELD BRANCH OFFICE STATEMENT LINE'
  const accountName = 'Everyday checking account for the household and shared bills'
  const rent = group('Fabrikam rent payment for the apartment on the corner of Springfield Avenue', [21, 22], '-900')
  rent.transactions = rent.transactions.map(t => ({ ...t, bank_description: `${long} ${t.id}` }))
  const same = group('Northwind Regional Public Library Members Association', [23], '-20')
  same.transactions[0].bank_description = same.merchant.toUpperCase()
  const single = group('Contoso', [24], '-30')
  single.transactions[0].bank_description = long
  groups.splice(0, groups.length, rent, same, single)
  account.name = accountName
  const dialog = page.getByRole('dialog', { name: 'Organize transactions' })
  // Whole means that no box around the text cuts it off.
  const whole = async (text: string) => {
    const at = dialog.getByText(text).last()
    await expect(at).toBeVisible()
    expect(await at.evaluate(el => {
      for (let e: Element | null = el; e && e.getAttribute('role') !== 'dialog'; e = e.parentElement) {
        if (e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).overflowX !== 'visible') return false
      }
      return true
    }), text).toBe(true)
  }
  try {
    for (const width of testInfo.project.name.startsWith('mobile') ? [320, 390] : [1280]) {
      await page.setViewportSize({ width, height: 900 })
      await page.goto('/transactions')
  await showAllTime(page)
      await page.getByRole('button', { name: /^Organize transactions/ }).click()
      await dialog.getByRole('button', { name: 'Continue' }).click()
      await whole(long)
      await expect(dialog.getByText('Same as the name')).toBeVisible()
      await dialog.getByRole('button', { name: `Show transactions for ${rent.merchant}` }).click()
      for (const text of [rent.merchant, `${long} 21`, `${long} 22`, accountName]) await whole(text)
      await expectFits(page)
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)

      const category = dialog.getByRole('button', { name: `Category for ${rent.merchant}` })
      if (!(await category.textContent())?.includes('Dining')) {
        await category.click()
        await page.getByRole('listbox').getByRole('option', { name: 'Dining' }).click()
        await dialog.getByRole('checkbox', { name: `Select ${rent.merchant} 21` }).uncheck()
      }
      await page.screenshot({ path: testInfo.outputPath(`organize-whole-${width}.png`) })
      await dialog.getByRole('button', { name: `Original records for ${rent.merchant} 22` }).click()
      const records = page.getByRole('dialog', { name: 'Original records' })
      await expect(records.getByText('bank-export.csv').first()).toBeVisible()
      await page.screenshot({ path: testInfo.outputPath(`organize-records-${width}.png`) })
      await records.getByRole('button', { name: 'Close' }).click()
      await expect(records).toHaveCount(0)
      await expect(category).toContainText('Dining')
      await expect(dialog.getByRole('checkbox', { name: `Select ${rent.merchant} 21` })).not.toBeChecked()
      await expect(dialog.getByRole('checkbox', { name: `Select ${rent.merchant} 22` })).toBeChecked()
    }
  } finally {
    account.name = 'Everyday checking'
  }
})

test('each suggestion says what it does and is applied, undone or dismissed as a whole', async ({ page }, testInfo) => {
  const { answered } = await serve(page)
  const dialog = page.getByRole('dialog', { name: 'Organize transactions' })
  const line = (name: RegExp) => dialog.getByRole('article', { name })
  await page.goto('/transactions')
  await showAllTime(page)
  await page.getByRole('button', { name: 'Organize transactions · 4' }).click()
  await expect(dialog.getByRole('article')).toHaveCount(4)
  await expect(line(/^Merge/)).toContainText('Same meaning · 2 transactions · Moves −$260.00 in reports')
  await expectFits(page)
  await expect(line(/^Merge/)).toContainText('Household budget Travel › Hotels → Travel (limits combined)')
  await expect(line(/^Merge/)).toContainText('Personal budget none → Travel (existing spending)')
  await page.screenshot({ path: testInfo.outputPath('suggestions.png') })

  await line(/^File/).getByRole('button', { name: /^Show transactions/ }).click()
  await expect(line(/^File/)).toContainText('Travel → Dining · 2 transactions')
  await expectFits(page)
  await page.screenshot({ path: testInfo.outputPath('suggestion-open.png') })
  await line(/^File/).getByRole('button', { name: 'Apply' }).click()
  await expect(dialog.getByText(/^Done: File Harbor/)).toBeVisible()
  await expect(line(/^File/)).toHaveCount(0)
  await expectFits(page)
  await page.screenshot({ path: testInfo.outputPath('suggestion-applied.png') })
  await dialog.getByRole('button', { name: 'Undo' }).click()
  await expect(dialog.getByText(/3 transactions are back/)).toBeVisible()

  await line(/^Remove/).getByRole('button', { name: 'Dismiss' }).click()
  await expect(line(/^Remove/)).toHaveCount(0)
  expect(answered).toEqual(['apply file:x:5', 'dismiss unused:9'])
  await page.keyboard.press('Escape')
  await expect(page.getByRole('button', { name: 'Organize transactions · 2' })).toBeVisible()
})
