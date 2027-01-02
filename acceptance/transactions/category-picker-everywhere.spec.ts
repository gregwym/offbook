import { mkdirSync } from 'node:fs'
import path from 'node:path'
import { expect, test, type Locator, type Page, type Route } from '@playwright/test'


async function showAllTime(page: Page) {
  await page.getByRole('button', { name: /^Transaction period: / }).click()
  await page.getByRole('dialog', { name: 'Transaction period' }).getByRole('button', { name: 'All time', exact: true }).click()
}
import { categoryTrigger } from '../fixtures/categoryPicker.mjs'
import { expectNoClipping, expectReachable } from '../fixtures/layout.mjs'
import { txAction, txRow } from '../fixtures/transactionRow.mjs'

// #959: the same nested, searchable picker with "+ New category" is used in
// the transaction row, bulk bar, split modal, rule form and personal budget
// form. Isolated synthetic data only; every API request is intercepted, so
// desktop and a 390px viewport run without a backend or model request.

const now = '2026-07-01T00:00:00Z'
const categories = [
  category(10, null, 'Food & Dining'),
  category(11, 10, 'Coffee', 'coffee'),
  category(20, null, 'Drinks'),
  category(21, 20, 'Coffee', 'drinks-coffee'),
  category(30, null, 'Household and Everyday Expenses With A Deliberately Long Parent Name'),
  category(31, 30, 'Extremely Long Subscription Category Name That Needs To Wrap Or Truncate Without Overflow', 'long-child'),
  category(50, null, 'Custom Snack', 'custom-snack', { is_system: false, user_id: 1 }),
]
const account = {
  id: 1, user_id: 1, name: 'Synthetic Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  primary_quote_asset_id: 1, balance: '1234.56', balance_complete: true, unpriced_assets: [], last_four: '1234',
  plaid_account_id: null, plaid_item_id: null, is_active: true, created_at: now, updated_at: now,
  last_sync_status: null, last_synced_at: null, last_sync_error: null, last_observed_at: null,
  last_observed_source: null, last_observed_balance: null, needs_attention: false,
}
const asset = { id: 1, symbol: 'USD', kind: 'fiat', display_name: 'US Dollar', quote_currency_asset_id: null, precision: 2, created_at: now, updated_at: now }
const txLabel = 'QA Catering Row'
const transaction = {
  id: 101, user_id: 1, account_id: 1, asset_id: 1, category_id: 31, kind: 'flow', amount: '-42.00',
  description: txLabel, description_clean: txLabel, merchant_name: txLabel, transaction_date: '2026-07-02',
  posted_date: '2026-07-02', source: 'manual',
  categorization_method: 'manual', transfer_pair_id: null, notes: null,
  pending: false, tags: [], auto_tags: [], hidden_at: null, created_at: now, updated_at: now,
}
const summary = {
  currency: 'USD', spending_complete: true, month: '2026-07', period_start: '2026-07-01T00:00:00Z',
  period_end: '2026-08-01T00:00:00Z', budget_count: 0, budgeted: '0', carryover: '0', available: '0',
  spent_in_budgets: '0', remaining: '0', not_in_budget: '0', total_spending: '0', unbudgeted: [],
}

function category(id: number, parentID: number | null, name: string, slug?: string, extra: Record<string, unknown> = {}) {
  return {
    id, parent_id: parentID, name, slug: slug ?? `cat-${id}`, icon: null, color: null, is_system: true,
    created_at: now, updated_at: now, ...extra,
  }
}

const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

async function mockApp(page: Page, writes: string[], scope: 'personal' | 'household' = 'personal') {
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request()
    const pathname = new URL(req.url()).pathname.replace('/api/v1', '')
    const method = req.method()
    if (method !== 'GET' && method !== 'HEAD') writes.push(`${method} ${pathname}`)

    if (pathname === '/setup/status') return json(route, { data: { bootstrapped: true, signup_mode: 'invite_only' } })
    if (pathname === '/me') return json(route, { data: { id: 1, user_id: 1, email: 'synthetic@example.test', is_admin: true } })
    if (pathname === '/me/scope') {
      return json(route, { data: scope === 'household'
        ? { active: 'household', available: ['personal', 'household'], household_id: 10 }
        : { active: 'personal', available: ['personal'], household_id: null } })
    }
    if (pathname === '/me/settings') return json(route, { data: { user_id: 1 } })
    if (pathname === '/ai/settings') return json(route, { data: { connections: [], use_cases: [] } })
    if (pathname === '/categories') return json(route, { data: categories, total: categories.length })
    if (pathname === '/accounts') return json(route, { data: [account], total: 1 })
    if (pathname === '/assets') return json(route, { data: [asset], total: 1 })
    if (pathname === '/transactions' && method === 'GET') return json(route, { data: [transaction], total: 1 })
    if (pathname === '/transactions/tags') return json(route, { data: [], total: 0 })
    if (pathname === '/categorization-rules' && method === 'GET') return json(route, { data: [], total: 0 })
    if (pathname === '/changes/runs') return json(route, { data: [], total: 0 })
    if (pathname === '/budgets' && method === 'GET') return json(route, { data: [], total: 0 })
    if (pathname === '/budgets/summary') return json(route, { data: summary })
    if (pathname === '/household') {
      return json(route, { data: {
        household: { id: 10, name: 'Synthetic House', created_at: now, updated_at: now },
        members: [{ id: 1, household_id: 10, user_id: 1, role: 'owner', joined_at: now }],
        role: 'owner',
      } })
    }
    if (method === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
}

async function screenshot(page: Page, testInfo: { attach: (name: string, options: { path: string; contentType: string }) => Promise<void> }, width: string, name: string) {
  const file = path.resolve('reports', `category-picker-${width}-${name}.png`)
  mkdirSync(path.dirname(file), { recursive: true })
  await page.screenshot({ path: file, fullPage: false })
  await testInfo.attach(`category-picker-${width}-${name}`, { path: file, contentType: 'image/png' })
  return file
}

async function verifyPicker(page: Page, scope: Locator, triggerName: string, width: string, name: string, testInfo: Parameters<typeof screenshot>[1]) {
  const trigger = categoryTrigger(scope, triggerName)
  await expect(trigger).toBeVisible()
  const original = (await trigger.locator('span').first().textContent()) ?? ''
  await trigger.click()
  const search = page.getByRole('combobox', { name: 'Search categories' })
  await expect(search).toBeFocused()
  const list = page.getByRole('listbox')
  await expect(list).toBeVisible()
  const options = list.getByRole('option')
  await expect(options.last()).toHaveText('+ New category')

  // Parent and child are visibly indented differently, and long names fit.
  const parent = options.filter({ hasText: /^Food & Dining$/ }).first()
  const child = options.filter({ hasText: /^Coffee$/ }).first()
  const padding = async (loc: Locator) => Number.parseInt(await loc.evaluate((el) => getComputedStyle(el).paddingLeft), 10)
  expect(await padding(child)).toBeGreaterThan(await padding(parent))
  await expectNoClipping(page, `${name} picker with long names`)
  await expectReachable(list)

  // Searching shows full paths, keeps same-name categories distinct, and
  // leaves "+ New category" at the end.
  await search.fill('coffee')
  await expect(options).toHaveText(['Food & Dining / Coffee', 'Drinks / Coffee', '+ New category'])
  await expectNoClipping(page, `${name} picker search`)
  await screenshot(page, testInfo, width, name)

  await list.getByRole('option', { name: '+ New category', exact: true }).click()
  const dlg = page.getByRole('dialog', { name: 'New category' })
  await expect(dlg).toBeVisible()
  await expect(dlg.getByLabel('Name')).toBeFocused()
  await expect(dlg.getByLabel('Name')).toHaveValue('coffee')
  await dlg.getByRole('button', { name: 'Cancel' }).click()
  await expect(dlg).toBeHidden()
  await expect(trigger).toBeFocused()
  await expect(trigger.locator('span').first()).toHaveText(original)
}

test.describe('nested category picker everywhere (#959)', () => {
  test('all five assignment pickers open, search, start and cancel a new category without writes or overflow', async ({ page }, testInfo) => {
    const width = (page.viewportSize()?.width ?? 1280) < 768 ? '390' : 'desktop'
    if (width === '390') await page.setViewportSize({ width: 390, height: 852 })
    const writes: string[] = []
    const errors: string[] = []
    page.on('console', (message) => { if (message.type() === 'error') errors.push(message.text()) })
    page.on('pageerror', (error) => errors.push(String(error)))
    await mockApp(page, writes)

    // 1. Transaction row picker (shows the long category's own name; its path is the tooltip).
    await page.goto('/transactions')
    await showAllTime(page)
    const row = txRow(page, txLabel)
    await expect(row).toBeVisible()
    const rowTrigger = categoryTrigger(row, `Category for ${txLabel}`)
    await expect(rowTrigger).toContainText('Extremely Long Subscription')
    await expect(rowTrigger).toHaveAttribute('title', /^Household and Everyday Expenses/)
    await verifyPicker(page, row, `Category for ${txLabel}`, width, 'row', testInfo)

    // 2. Bulk action bar picker.
    await page.getByRole('button', { name: 'Select', exact: true }).click()
    await page.getByRole('checkbox', { name: /^Select all \d+ selectable transactions on this page$/ }).check()
    const bar = page.getByRole('region', { name: 'Bulk actions' })
    await expect(bar).toContainText('1 selected')
    await verifyPicker(page, bar, 'Set category for selected', width, 'bulk', testInfo)
    await expect(bar).toContainText('1 selected')
    await bar.getByRole('button', { name: 'Clear' }).click()

    // 3. Split modal picker for a part.
    await txAction(page, txLabel, `Split ${txLabel}`)
    const split = page.getByRole('dialog', { name: `Split ${txLabel}` })
    await expect(split).toBeVisible()
    await verifyPicker(page, split, 'Category for part 1', width, 'split', testInfo)
    await expect(split).toBeVisible()
    await split.getByRole('button', { name: 'Cancel' }).click()
    await expect(split).toBeHidden()

    // 4. Rule form picker.
    await page.goto('/rules')
    await page.getByRole('button', { name: 'New rule' }).click()
    const ruleDlg = page.getByRole('dialog', { name: 'New rule' })
    await expect(ruleDlg).toBeVisible()
    await verifyPicker(page, ruleDlg, 'Category', width, 'rule', testInfo)
    await expect(ruleDlg).toBeVisible()
    await ruleDlg.getByRole('button', { name: 'Cancel' }).click()
    await expect(ruleDlg).toBeHidden()

    // 5. Personal budget form picker.
    await page.goto('/budgets')
    await page.getByRole('button', { name: 'New budget' }).click()
    const budgetDlg = page.getByRole('dialog', { name: 'New budget' })
    await expect(budgetDlg).toBeVisible()
    await verifyPicker(page, budgetDlg, 'Category', width, 'budget', testInfo)
    await expect(budgetDlg).toBeVisible()
    await budgetDlg.getByRole('button', { name: 'Cancel' }).click()
    await expect(budgetDlg).toBeHidden()

    expect(writes, 'opening, searching, starting and canceling create no category, transaction, split, rule or budget').toEqual([])
    expect(errors).toEqual([])
  })

  // A small phone, a tall one, and one held sideways.
  test('every menu and picker can be read and tapped on a phone', async ({ page }, testInfo) => {
    await mockApp(page, [])
    for (const [width, height] of [[320, 568], [393, 852], [844, 390]]) {
      await page.setViewportSize({ width, height })
      await page.goto('/transactions')
    await showAllTime(page)
      const open = async (scope: Page | Locator, trigger: string, list: Locator) => {
        await scope.getByRole('button', { name: trigger, exact: true }).locator('visible=true').click()
        await expectReachable(list)
        await page.screenshot({ path: testInfo.outputPath(`${width}-${trigger.replace(/\W+/g, '-')}.png`) })
        await page.keyboard.press('Escape')
        await expect(list).toBeHidden()
      }
      const row = txRow(page, txLabel)
      await expect(row).toBeVisible()
      await open(row, `Category for ${txLabel}`, page.getByRole('listbox'))
      await open(page, 'Account menu', page.getByRole('menu'))
      if (width < 768) await open(page, 'More', page.getByRole('menu'))
      await page.getByRole('button', { name: 'Select', exact: true }).click()
      await page.getByRole('checkbox', { name: /^Select all \d+ selectable transactions on this page$/ }).check()
      await open(page.getByRole('region', { name: 'Bulk actions' }), 'Set category for selected', page.getByRole('listbox'))
      await txAction(page, txLabel, `Split ${txLabel}`)
      const split = page.getByRole('dialog', { name: `Split ${txLabel}` })
      await open(split, 'Category for part 2', page.getByRole('listbox'))
      await page.goto('/accounts')
      await open(page, `Manage ${account.name}`, page.getByRole('menu'))
    }
  })

  // A browser test has no phone keyboard. What it does to the page is shrink the
  // visual viewport while the page keeps its size, so the button can be under it.
  test('a picker stays above the phone keyboard', async ({ page }, testInfo) => {
    await mockApp(page, [])
    await page.addInitScript(() => {
      const view = Object.assign(new EventTarget(), { offsetTop: 0, height: window.innerHeight })
      Object.defineProperty(window, 'visualViewport', { value: view })
    })
    for (const [width, height] of [[320, 568], [393, 852], [844, 390]]) {
      await page.setViewportSize({ width, height })
      await page.goto('/transactions')
    await showAllTime(page)
      await expect(txRow(page, txLabel)).toBeVisible()
      await page.getByRole('button', { name: 'Select', exact: true }).click()
      await page.getByRole('checkbox', { name: /^Select all \d+ selectable transactions on this page$/ }).check()
      const trigger = page.getByRole('region', { name: 'Bulk actions' }).getByRole('button', { name: 'Set category for selected' })
      await trigger.click()
      const box = page.getByRole('combobox', { name: 'Search categories' })
      await expect(box).toBeFocused()
      // The keyboard begins just above the button.
      const visible = Math.floor((await trigger.boundingBox())!.y) - 10
      await page.evaluate((left) => {
        Object.assign(window.visualViewport!, { height: left })
        window.visualViewport!.dispatchEvent(new Event('resize'))
      }, visible)
      const inside = async (what: Locator) => {
        const at = (await what.boundingBox())!
        expect(at.y).toBeGreaterThanOrEqual(0)
        expect(at.y + at.height).toBeLessThanOrEqual(visible)
      }
      const list = page.getByRole('listbox')
      await inside(box)
      await inside(list)
      await inside(list.getByRole('option').first())
      await page.screenshot({ path: testInfo.outputPath(`${width}-keyboard.png`) })
      await box.fill('coffee')
      await inside(box)
      await inside(list.getByRole('option').first())
      await list.getByRole('option').first().click()
      await expect(list).toBeHidden()
    }
  })

  test('shared household budget includes the shared custom catalog and admin create option', async ({ page }, testInfo) => {
    if ((page.viewportSize()?.width ?? 1280) < 768) await page.setViewportSize({ width: 390, height: 852 })
    const writes: string[] = []
    const errors: string[] = []
    page.on('console', (message) => { if (message.type() === 'error') errors.push(message.text()) })
    page.on('pageerror', (error) => errors.push(String(error)))
    await mockApp(page, writes, 'household')
    await page.goto('/h/budgets')
    await page.getByRole('button', { name: 'New shared budget' }).click()
    const dlg = page.getByRole('dialog', { name: 'New shared budget' })
    await expect(dlg).toBeVisible()
    const trigger = categoryTrigger(dlg, 'Category')
    await trigger.click()
    const list = page.getByRole('listbox')
    const options = list.getByRole('option')
    await expect(options.filter({ hasText: 'Custom Snack' })).toHaveCount(1)
    await expect(options.filter({ hasText: '+ New category' })).toHaveCount(1)
    await page.getByRole('combobox', { name: 'Search categories' }).fill('custom')
    await expect(options).toHaveText(['Custom Snack', '+ New category'])
    await page.getByRole('combobox', { name: 'Search categories' }).fill('coffee')
    await expect(options).toHaveText(['Food & Dining / Coffee', 'Drinks / Coffee', '+ New category'])
    await expectNoClipping(page, 'household budget picker')
    await testInfo.attach('household-budget-picker', { body: await page.screenshot(), contentType: 'image/png' })
    await page.keyboard.press('Escape')
    await expect(page.getByRole('listbox')).toBeHidden()
    await dlg.getByRole('button', { name: 'Cancel' }).click()
    await expect(dlg).toBeHidden()
    expect(writes).toEqual([])
    expect(errors).toEqual([])
  })
})
