import { mkdirSync } from 'node:fs'
import path from 'node:path'
import { expect, test, type Locator, type Page, type Route } from '@playwright/test'
import { contrastViolations, expectNoClipping, expectNoOverflow } from '../fixtures/layout.mjs'

// #1155: mixed transaction lists name each row's account at every width, mark
// each row's category with a thin color strip on the far left, and keep
// selection out of the way until Select is chosen. Isolated synthetic data
// only; every API request is intercepted, so Chromium renders the real build
// without a backend or production accounts.

const now = '2026-07-01T00:00:00Z'

async function showAllTime(page: Page) {
  await page.getByRole('button', { name: /^Transaction period: / }).click()
  await page.getByRole('dialog', { name: 'Transaction period' }).getByRole('button', { name: 'All time', exact: true }).click()
}

const LONG_ACCOUNT = 'Joint Household Emergency Savings Account With A Very Long Name That Keeps Going'
const BROKERAGE = 'Long Named Taxable Brokerage Account For The Whole Household'
const LONG_CATEGORY = 'Household Subscriptions And Streaming Services With A Deliberately Long Name'

const accounts = [
  account(1, 'Blue Checking', 'checking'),
  account(2, LONG_ACCOUNT, 'checking'),
  account(3, BROKERAGE, 'investment', {
    balance: '2500.00',
    positions: [{ asset_id: 2, symbol: 'SYN', kind: 'equity', quantity: '5', value: '125.00' }],
  }),
]
const assets = [asset(1, 'USD', 'fiat', 2), asset(2, 'SYN', 'equity', 4)]
const categories = [
  category(1, 'Groceries', '#84CC16', 'shopping-cart'),
  category(2, 'Utilities', '#EAB308', 'zap'),
  category(3, 'Custom Snack', null, null, { is_system: false, user_id: 1 }),
  category(4, 'Investment Sells', '#7C3AED', 'arrow-up-from-line'),
  category(40, LONG_CATEGORY, '#A855F7', 'repeat'),
]

function account(id: number, name: string, type: string, extra: Record<string, unknown> = {}) {
  return {
    id, user_id: 1, name, institution_slug: 'manual', account_type: type, currency: 'USD',
    primary_quote_asset_id: 1, balance: '1234.56', balance_complete: true, unpriced_assets: [], last_four: '1234',
    plaid_account_id: null, plaid_item_id: null, is_active: true, created_at: now, updated_at: now,
    last_sync_status: null, last_synced_at: null, last_sync_error: null, last_observed_at: null,
    last_observed_source: null, last_observed_balance: null, needs_attention: false, ...extra,
  }
}

function asset(id: number, symbol: string, kind: string, precision: number) {
  return { id, symbol, kind, display_name: symbol, quote_currency_asset_id: null, precision, created_at: now, updated_at: now }
}

function category(id: number, name: string, color: string | null, icon: string | null, extra: Record<string, unknown> = {}) {
  return {
    id, parent_id: null, name, slug: `cat-${id}`, icon, color, is_system: true,
    created_at: now, updated_at: now, ...extra,
  }
}

function transaction(id: number, description: string, accountID: number, extra: Record<string, unknown> = {}) {
  return {
    id, user_id: 1, account_id: accountID, asset_id: 1, category_id: null, kind: 'flow', amount: '-42.00',
    description, description_clean: null, merchant_name: null, transaction_date: '2026-07-02',
    posted_date: '2026-07-02', source: 'manual', categorization_method: 'manual', transfer_pair_id: null,
    notes: null, pending: false, tags: [], auto_tags: [], hidden_at: null, created_at: now, updated_at: now, ...extra,
  }
}

const seedTransactions = () => [
  transaction(101, 'QA Cafe Blue', 1, {
    merchant_name: 'Same Cafe', category_id: 2, amount: '-42.00', pending: true, tags: ['reimbursable'],
  }),
  transaction(102, 'QA Cafe Long', 2, { merchant_name: 'Same Cafe', category_id: 40, amount: '-42.00' }),
  transaction(103, 'QA Uncategorized', 2, { category_id: null, amount: '-9.99' }),
  transaction(104, 'QA Custom Snack', 1, { category_id: 3, amount: '-5.50' }),
  transaction(105, 'QA Split', 1, {
    category_id: 1, amount: '-20.00',
    splits: [
      { id: 1, transaction_id: 105, category_id: 1, amount: '-12.00' },
      { id: 2, transaction_id: 105, category_id: 2, amount: '-8.00' },
    ],
  }),
  transaction(106, 'QA Adjustment', 1, { kind: 'adjustment', category_id: null, amount: '4.00' }),
  transaction(201, 'QA Trade Sec', 3, {
    kind: 'trade_leg', asset_id: 2, category_id: 4, amount: '-0.5', transfer_pair_id: 202,
  }),
  transaction(202, 'QA Trade Cash', 3, {
    kind: 'trade_leg', asset_id: 1, category_id: 4, amount: '25.00', transfer_pair_id: 201,
  }),
]

const summary = {
  currency: 'USD', spending_complete: true, month: '2026-07', period_start: '2026-07-01T00:00:00Z',
  period_end: '2026-08-01T00:00:00Z', budget_count: 0, budgeted: '0', carryover: '0', available: '0',
  spent_in_budgets: '0', remaining: '0', not_in_budget: '0', total_spending: '0', unbudgeted: [],
}

const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

async function mockApp(page: Page) {
  const state = seedTransactions()
  const writes: string[] = []
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request()
    const pathname = new URL(req.url()).pathname.replace('/api/v1', '')
    const method = req.method()
    const query = new URL(req.url()).searchParams
    if (method !== 'GET') writes.push(`${method} ${pathname}`)

    if (pathname === '/setup/status') return json(route, { data: { bootstrapped: true, signup_mode: 'invite_only' } })
    if (pathname === '/me') return json(route, { data: { id: 1, user_id: 1, email: 'synthetic@example.test', is_admin: true } })
    if (pathname === '/me/scope') return json(route, { data: { active: 'personal', available: ['personal'], household_id: null } })
    if (pathname === '/me/settings') return json(route, { data: { user_id: 1 } })
    if (pathname === '/ai/settings') return json(route, { data: { connections: [], use_cases: [] } })
    if (pathname === '/categories') return json(route, { data: categories, total: categories.length })
    if (pathname === '/assets') return json(route, { data: assets, total: assets.length })
    if (pathname === '/accounts') return json(route, { data: accounts, total: accounts.length })
    const accountMatch = pathname.match(/^\/accounts\/(\d+)$/)
    if (accountMatch) return json(route, { data: accounts.find((a) => a.id === Number(accountMatch[1])) })
    if (pathname === '/transactions/tags') return json(route, { data: [{ name: 'reimbursable', count: 1 }], total: 1 })
    if (pathname === '/budgets/summary') return json(route, { data: summary })
    if (pathname === '/transactions' && method === 'GET') {
      if (query.has('unsettled')) return json(route, { data: [], total: 0 })
      let rows = state.map((t) => ({ ...t }))
      if (query.get('account_id')) rows = rows.filter((t) => t.account_id === Number(query.get('account_id')))
      if (query.get('tag')) rows = rows.filter((t) => (t.tags as string[] | undefined)?.includes(query.get('tag')!) ?? false)
      if (query.get('search')) {
        const needle = query.get('search')!.toLowerCase()
        rows = rows.filter((t) => String(t.description ?? '').toLowerCase().includes(needle))
      }
      if (query.get('asset_id')) {
        const assetID = Number(query.get('asset_id'))
        rows = rows.filter((t) => t.asset_id === assetID)
        if (assetID === 2) {
          const security = rows.find((t) => t.asset_id === 2)!
          const cash = state.find((t) => t.id === security.transfer_pair_id)!
          rows = [{ ...security, trade_partner: { ...cash } }]
        }
      }
      return json(route, { data: rows, total: rows.length })
    }
    const patchMatch = pathname.match(/^\/transactions\/(\d+)$/)
    if (patchMatch && method === 'PATCH') {
      const id = Number(patchMatch[1])
      const body = req.postDataJSON() as { category_id?: number; clear_category?: boolean }
      const row = state.find((t) => t.id === id)
      if (row) {
        row.category_id = body.clear_category ? null : body.category_id ?? row.category_id
        row.categorization_method = 'manual'
      }
      return json(route, { data: row })
    }
    if (pathname === '/transactions/bulk-edit' && method === 'POST') {
      const body = req.postDataJSON() as { ids: number[]; category_id?: number; clear_category?: boolean; hidden?: boolean }
      for (const row of state) {
        if (!body.ids.includes(row.id)) continue
        if (body.clear_category) row.category_id = null
        if (body.category_id !== undefined) row.category_id = body.category_id
        if (body.hidden !== undefined) row.hidden_at = body.hidden ? '2026-07-03T00:00:00Z' : null
        row.categorization_method = 'manual'
      }
      return json(route, { data: { updated: body.ids.length, skipped_split: 0, receipt_id: 1 } })
    }
    if (method === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
  return { state, writes }
}

const rowByLabel = (page: Page, label: string) =>
  page.getByRole('row').filter({ has: page.getByRole('button', { name: `Open ${label}`, exact: true }) })

const triggerFor = (page: Page, label: string) =>
  page.getByRole('button', { name: `Category for ${label}`, exact: true }).locator('visible=true').first()

async function paintOf(locator: Locator, property: 'backgroundColor' | 'color' | 'borderColor') {
  return locator.evaluate((el, prop) => {
    const canvas = document.createElement('canvas')
    canvas.width = 1
    canvas.height = 1
    const ctx = canvas.getContext('2d', { willReadFrequently: true })!
    ctx.clearRect(0, 0, 1, 1)
    ctx.fillStyle = 'rgba(0, 0, 0, 0)'
    ctx.fillStyle = getComputedStyle(el)[prop]
    ctx.fillRect(0, 0, 1, 1)
    return Array.from(ctx.getImageData(0, 0, 1, 1).data)
  }, property)
}

function luminance([r, g, b]: number[]) {
  const linear = (value: number) => {
    const srgb = value / 255
    return srgb <= 0.04045 ? srgb / 12.92 : ((srgb + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * linear(r) + 0.7152 * linear(g) + 0.0722 * linear(b)
}

function contrastRatio(foreground: number[], background: number[]) {
  const a = luminance(foreground)
  const b = luminance(background)
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)
}

async function boxOf(locator: Locator) {
  await expect(locator).toBeVisible()
  const box = await locator.boundingBox()
  expect(box, 'element is rendered').not.toBeNull()
  return box!
}

async function checkRowLabel(page: Page, label: string, accountName: string, wide: boolean, where: string) {
  const row = rowByLabel(page, label)
  await expect(row).toBeVisible()
  const inline = row.getByText(`· ${accountName}`, { exact: true })
  const column = row.getByText(accountName, { exact: true })
  if (wide) {
    await expect(column, `${where} ${label}: wide Account column`).toBeVisible()
    await expect(inline, `${where} ${label}: inline mark hidden at @4xl`).toBeHidden()
  } else {
    await expect(inline, `${where} ${label}: inline account name`).toBeVisible()
    await expect(column, `${where} ${label}: wide Account column hidden`).toBeHidden()
  }
  const mark = wide ? column : inline
  expect(await inline.count(), `${where} ${label}: only one inline account mark`).toBe(1)
  expect(await column.count(), `${where} ${label}: only one wide account mark`).toBe(1)
  if (!wide) {
    expect(await inline.evaluate((el) => Boolean(el.parentElement?.querySelector('time'))), `${where} ${label}: account sits beside the date`).toBe(true)
  }
  const amount = row.locator('[role="cell"].text-right')
  const [markBox, amountBox, rowBox] = await Promise.all([boxOf(mark), boxOf(amount), boxOf(row)])
  expect(markBox.x, `${where} ${label}: account starts inside the row`).toBeGreaterThanOrEqual(rowBox.x - 1)
  expect(markBox.y, `${where} ${label}: account starts inside the row`).toBeGreaterThanOrEqual(rowBox.y - 1)
  expect(markBox.x + markBox.width, `${where} ${label}: account does not push the amount`).toBeLessThanOrEqual(amountBox.x + 1)
  expect(markBox.y + markBox.height, `${where} ${label}: account stays inside the row`).toBeLessThanOrEqual(rowBox.y + rowBox.height + 1)
  expect(amountBox.x + amountBox.width, `${where} ${label}: amount stays inside the row`).toBeLessThanOrEqual(rowBox.x + rowBox.width + 1)
}

async function checkStrip(page: Page, label: string, expected: number[] | 'neutral', theme: string, where: string) {
  const row = rowByLabel(page, label)
  await expect(row).toBeVisible()
  const strip = row.locator('.category-strip')
  await expect(strip, `${where} ${label}: category strip`).toBeAttached()
  const stripBox = await boxOf(strip)
  const rowBox = await boxOf(row)
  expect(Math.abs(stripBox.width - 3), `${where} ${label}: strip is about 3px wide`).toBeLessThan(1)
  expect(stripBox.x, `${where} ${label}: strip sits at the row's far left edge`).toBeGreaterThanOrEqual(rowBox.x - 1)
  expect(stripBox.x, `${where} ${label}: strip sits at the row's far left edge`).toBeLessThanOrEqual(rowBox.x + 1)
  expect(stripBox.y, `${where} ${label}: strip starts at the row's top`).toBeLessThanOrEqual(rowBox.y + 1)
  expect(stripBox.y + stripBox.height, `${where} ${label}: strip spans the row's height`).toBeGreaterThanOrEqual(rowBox.y + rowBox.height - 2)
  expect(await strip.evaluate((el) => getComputedStyle(el).pointerEvents), `${where} ${label}: strip does not block clicks`).toBe('none')
  const paint = await paintOf(strip, 'backgroundColor')
  expect(paint[3], `${where} ${label}: strip is opaque`).toBe(255)
  if (expected === 'neutral') {
    const neutral = theme === 'dark' ? [66, 73, 97, 255] : [215, 220, 230, 255]
    expect(paint, `${where} ${label}: neutral strip`).toEqual(neutral)
  } else {
    expect(paint, `${where} ${label}: strip takes the category color`).toEqual(expected)
  }
  return { stripBox, rowBox }
}

async function checkNoCategoryDotOrTint(page: Page, label: string, where: string) {
  const trigger = triggerFor(page, label)
  expect(await trigger.locator('.dot, .category-chip').count(), `${where} ${label}: no dot or tinted chip`).toBe(0)
  const background = await paintOf(trigger, 'backgroundColor')
  expect(background[3], `${where} ${label}: category text has no background tint`).toBe(0)
  // The category is plain readable text inside the row, not an icon tile.
  expect(await rowByLabel(page, label).locator('span.inline-grid').count(), `${where} ${label}: no duplicate category icon`).toBe(0)
}

async function checkLabels(page: Page, widthName: string, theme: string) {
  const where = `${widthName}-${theme}`
  expect(await page.evaluate(() => document.documentElement.classList.contains('dark')), `${where}: theme class`).toBe(theme === 'dark')
  const background = await page.evaluate(() => getComputedStyle(document.body).backgroundColor)
  expect(theme === 'dark' ? /rgb\(17, 20, 36\)/.test(background) : /rgb\(246, 247, 251\)/.test(background), `${where}: ${background}`).toBe(true)
  const table = page.locator('[role="table"][aria-label="Transactions"]')
  await expect(table).toBeVisible()
  for (const label of ['QA Cafe Blue', 'QA Cafe Long', 'QA Uncategorized', 'QA Custom Snack', 'QA Split']) {
    await expect(rowByLabel(page, label)).toBeVisible()
  }
  const containerWidth = await table.evaluate((el) => el.parentElement!.getBoundingClientRect().width)
  if (widthName === 'phone') expect(containerWidth, 'phone uses the narrow container').toBeLessThan(672)
  if (widthName === 'tablet') {
    expect(containerWidth, 'tablet uses the medium container').toBeGreaterThanOrEqual(672)
    expect(containerWidth, 'tablet is below @4xl').toBeLessThan(896)
  }
  if (widthName === 'desktop') expect(containerWidth, 'desktop uses the wide container').toBeGreaterThanOrEqual(896)
  const wide = containerWidth >= 896

  const accountHeader = page.getByRole('columnheader', { name: 'Account', exact: true })
  if (wide) await expect(accountHeader).toBeVisible()
  else await expect(accountHeader).toBeHidden()

  // Browsing has no checkboxes and reserves no selection column; Select is offered.
  await expect(table.getByRole('checkbox')).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeVisible()
  const search = page.getByPlaceholder('description or merchant')
  const placeholderFits = await search.evaluate((el) => {
    const input = el as HTMLInputElement
    const ctx = document.createElement('canvas').getContext('2d')!
    const hint = getComputedStyle(input, '::placeholder')
    ctx.font = `${hint.fontSize} ${hint.fontFamily}`
    const cs = getComputedStyle(input)
    return ctx.measureText(input.placeholder).width + parseFloat(cs.paddingLeft) + parseFloat(cs.paddingRight) <= input.clientWidth
  })
  expect(placeholderFits, `${where}: search placeholder fits beside Select`).toBe(true)
  const firstRowBox = await boxOf(rowByLabel(page, 'QA Cafe Blue'))
  const merchantHeaderBox = await boxOf(table.getByText('Merchant · Date', { exact: true }))
  expect(merchantHeaderBox.x - firstRowBox.x, `${where}: no empty checkbox column before the merchant`).toBeLessThanOrEqual(24)
  const firstNameBox = await boxOf(rowByLabel(page, 'QA Cafe Blue').getByText('Same Cafe', { exact: true }).first())
  const firstStripBox = await boxOf(rowByLabel(page, 'QA Cafe Blue').locator('.category-strip'))
  expect(firstNameBox.x, `${where}: name clears the left strip without an empty column`).toBeGreaterThanOrEqual(firstStripBox.x + firstStripBox.width + 6)
  expect(firstNameBox.x - firstRowBox.x, `${where}: row content starts at the row padding`).toBeLessThanOrEqual(24)

  // Same day, same merchant and same amount on two accounts stay distinct.
  await checkRowLabel(page, 'QA Cafe Blue', 'Blue Checking', wide, where)
  await checkRowLabel(page, 'QA Cafe Long', LONG_ACCOUNT, wide, where)
  await checkRowLabel(page, 'QA Uncategorized', LONG_ACCOUNT, wide, where)
  await checkRowLabel(page, 'QA Custom Snack', 'Blue Checking', wide, where)

  // Pending and tagged rows keep their other clues as well.
  await expect(rowByLabel(page, 'QA Cafe Blue').getByText('Pending', { exact: true })).toBeVisible()
  await expect(rowByLabel(page, 'QA Cafe Blue').getByRole('button', { name: 'Show transactions tagged reimbursable' })).toBeVisible()

  // Left strips: each row uses its category color, aligned down the list;
  // uncategorized, custom without color and splits stay neutral.
  const yellowStrip = [234, 179, 8, 255]
  const greenStrip = [132, 204, 22, 255]
  const purpleStrip = [168, 85, 247, 255]
  const sidesStrip = [124, 58, 237, 255]
  const rows = [
    ['QA Cafe Blue', yellowStrip], ['QA Cafe Long', purpleStrip], ['QA Uncategorized', 'neutral'],
    ['QA Custom Snack', 'neutral'], ['QA Split', 'neutral'], ['QA Adjustment', 'neutral'],
  ] as const
  let stripX: number | undefined
  for (const [label, color] of rows) {
    const { stripBox, rowBox } = await checkStrip(page, label, color, theme, where)
    if (stripX === undefined) stripX = stripBox.x
    expect(Math.abs(stripBox.x - stripX!), `${where} ${label}: strip aligns with the row above`).toBeLessThan(0.6)
    expect(rowBox.x, `${where} ${label}: row left edges align`).toBeLessThanOrEqual(firstRowBox.x + 1)
  }

  // Read-only paired trade: same strip treatment and both amounts readable.
  const trade = rowByLabel(page, 'Sell SYN')
  await checkRowLabel(page, 'Sell SYN', BROKERAGE, wide, where)
  await checkStrip(page, 'Sell SYN', sidesStrip, theme, where)
  await expect(trade.getByText('Investment Sells', { exact: true })).toBeVisible()
  expect(await trade.locator('.dot, .category-chip').count()).toBe(0)
  const amounts = trade.locator('[role="cell"].text-right')
  await expect(amounts.getByText(/SYN/)).toBeVisible()
  await expect(amounts.getByText(/25\.00/)).toBeVisible()
  expect(await trade.getByRole('button', { name: 'Category for Sell SYN' }).count()).toBe(0)

  // Category names remain readable text; long names stay in the row and readable in full.
  await checkNoCategoryDotOrTint(page, 'QA Cafe Blue', where)
  await checkNoCategoryDotOrTint(page, 'QA Uncategorized', where)
  await checkNoCategoryDotOrTint(page, 'QA Custom Snack', where)
  const longTrigger = triggerFor(page, 'QA Cafe Long')
  await expect(longTrigger).toContainText(LONG_CATEGORY.slice(0, 10))
  await expect(longTrigger).toHaveAttribute('title', LONG_CATEGORY)
  const longRow = rowByLabel(page, 'QA Cafe Long')
  const categoryBox = await boxOf(longTrigger)
  const amountBox = await boxOf(longRow.locator('[role="cell"].text-right'))
  const longRowBox = await boxOf(longRow)
  const overlapsAmount = categoryBox.x < amountBox.x + amountBox.width && categoryBox.x + categoryBox.width > amountBox.x &&
    categoryBox.y < amountBox.y + amountBox.height && categoryBox.y + categoryBox.height > amountBox.y
  expect(overlapsAmount, `${where}: long category does not collide with amount`).toBe(false)
  expect(categoryBox.x, `${where}: category starts inside the row`).toBeGreaterThanOrEqual(longRowBox.x - 1)
  expect(categoryBox.x + categoryBox.width, `${where}: category stays inside the row`).toBeLessThanOrEqual(longRowBox.x + longRowBox.width + 1)

  // A representative table screenshot for each theme on phone, tablet and desktop.
  const dir = process.env.LABELS_SCREENSHOT_DIR ?? path.resolve('reports', 'transaction-labels')
  mkdirSync(dir, { recursive: true })
  await page.screenshot({ path: path.join(dir, `${widthName}-${theme}.png`) })

  await expectNoOverflow(page)
  await expectNoClipping(page, where)
  expect(await contrastViolations(page), `${where}: text contrast`).toEqual([])
}

test.describe('transaction account and category labels (#1155)', () => {
  test('phone, tablet and desktop containers in light theme', async ({ page }, testInfo) => {
    test.setTimeout(60_000)
    await mockApp(page)
    await page.addInitScript(() => localStorage.setItem('offbook.theme', 'light'))
    for (const [name, size] of [
      ['phone', { width: 393, height: 852 }],
      ['tablet', { width: 910, height: 900 }],
      ['desktop', { width: 1280, height: 900 }],
    ] as const) {
      await page.setViewportSize(size)
      await page.goto('/transactions')
    await showAllTime(page)
      await checkLabels(page, name, 'light')
      await testInfo.attach(`${name}-light`, {
        path: path.join(process.env.LABELS_SCREENSHOT_DIR ?? path.resolve('reports', 'transaction-labels'), `${name}-light.png`),
        contentType: 'image/png',
      })
    }
  })

  test('phone, tablet and desktop containers in dark theme', async ({ page }) => {
    test.setTimeout(60_000)
    await mockApp(page)
    await page.addInitScript(() => localStorage.setItem('offbook.theme', 'dark'))
    for (const [name, size] of [
      ['phone', { width: 393, height: 852 }],
      ['tablet', { width: 910, height: 900 }],
      ['desktop', { width: 1280, height: 900 }],
    ] as const) {
      await page.setViewportSize(size)
      await page.goto('/transactions')
    await showAllTime(page)
      await checkLabels(page, name, 'dark')
    }
  })

  test('selection flow on phone and desktop: Select, all, cancel, re-enter clean, bulk edit, back to browsing', async ({ page }, testInfo) => {
    test.setTimeout(90_000)
    const { writes } = await mockApp(page)
    await page.addInitScript(() => localStorage.setItem('offbook.theme', 'light'))
    const dir = process.env.LABELS_SCREENSHOT_DIR ?? path.resolve('reports', 'transaction-labels')
    mkdirSync(dir, { recursive: true })

    for (const [name, size] of [['phone', { width: 393, height: 852 }], ['desktop', { width: 1280, height: 900 }]] as const) {
      writes.length = 0
      await page.setViewportSize(size)
      await page.goto('/transactions')
    await showAllTime(page)
      await expect(rowByLabel(page, 'QA Cafe Blue')).toBeVisible()
      const table = page.locator('[role="table"][aria-label="Transactions"]')
      const blueRow = rowByLabel(page, 'QA Cafe Blue')
      const select = page.getByRole('button', { name: 'Select', exact: true })
      await expect(select).toBeVisible()
      await expect(table.getByRole('checkbox')).toHaveCount(0)

      // Normal browsing: content aligned to the row padding, strip at the edge.
      const rowBox = await boxOf(blueRow)
      const stripBefore = await boxOf(blueRow.locator('.category-strip'))
      const nameBefore = await boxOf(blueRow.getByText('Same Cafe', { exact: true }).first())
      expect(nameBefore.x - rowBox.x, `${name}: browsing starts at row padding`).toBeLessThanOrEqual(24)
      expect(stripBefore.x, `${name}: strip at the left edge`).toBeLessThanOrEqual(rowBox.x + 1)

      // Enter selection: only editable flows get boxes; non-editable rows stay blank.
      await select.click()
      await expect(page.getByRole('button', { name: 'Cancel', exact: true })).toBeVisible()
      const selectAll = page.getByRole('checkbox', { name: 'Select all 5 selectable transactions on this page' })
      await expect(selectAll).toBeVisible()
      const bar = page.getByRole('region', { name: 'Bulk actions' })
      await expect(bar).toContainText('0 selected of 5 selectable on this page')
      const checkboxBoxes = []
      for (const label of ['QA Cafe Blue', 'QA Split', 'QA Uncategorized']) {
        const box = page.getByRole('checkbox', { name: `Select ${label}`, exact: true })
        await expect(box).toBeVisible()
        await expect(box).toBeEnabled()
        checkboxBoxes.push(await boxOf(box))
      }
      for (const box of checkboxBoxes) expect(box.x).toBeCloseTo(checkboxBoxes[0].x, 0)
      const headerBox = await boxOf(selectAll)
      expect(headerBox.x).toBeCloseTo(checkboxBoxes[0].x, 0)
      for (const label of ['QA Adjustment', 'Sell SYN']) {
        await expect(page.getByRole('checkbox', { name: `Select ${label}`, exact: true })).toHaveCount(0)
      }
      // The strip did not move or gain a column when selection opened.
      const stripDuring = await boxOf(blueRow.locator('.category-strip'))
      expect(stripDuring.x).toBeCloseTo(stripBefore.x, 0)
      expect(stripDuring.width).toBeCloseTo(stripBefore.width, 0)
      const checkboxBox = checkboxBoxes[0]
      expect(stripDuring.x + stripDuring.width).toBeLessThanOrEqual(checkboxBox.x + 1)
      await expectNoOverflow(page)
      await expectNoClipping(page, `${name} selecting`)

      await selectAll.check()
      await expect(bar).toContainText('5 selected of 5 selectable on this page')
      await expect(selectAll).toBeChecked()
      await page.getByRole('checkbox', { name: 'Select QA Cafe Blue', exact: true }).uncheck()
      await expect(bar).toContainText('4 selected of 5 selectable on this page')
      await expect(selectAll).toBeChecked({ checked: false })
      expect(await selectAll.evaluate((el) => (el as HTMLInputElement).indeterminate)).toBe(true)
      await selectAll.check()
      await expect(bar).toContainText('5 selected of 5 selectable on this page')
      await expectNoClipping(page, `${name} selection bar`)
      await page.screenshot({ path: path.join(dir, `${name}-light-selecting.png`) })
      await testInfo.attach(`${name}-light-selecting`, {
        path: path.join(dir, `${name}-light-selecting.png`), contentType: 'image/png',
      })

      // Cancel exits without writing or keeping old checks.
      await page.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(table.getByRole('checkbox')).toHaveCount(0)
      await expect(bar).toHaveCount(0)
      await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeVisible()
      expect(writes, `${name}: Cancel writes nothing`).toEqual([])

      // Re-enter: no old selection, choose one row and complete a bulk edit.
      await page.getByRole('button', { name: 'Select', exact: true }).click()
      await expect(page.getByRole('checkbox', { name: 'Select QA Cafe Blue', exact: true })).not.toBeChecked()
      await expect(bar).toContainText('0 selected of 5 selectable on this page')
      await page.getByRole('checkbox', { name: 'Select QA Uncategorized', exact: true }).check()
      await expect(bar).toContainText('1 selected of 5 selectable on this page')
      await bar.getByRole('button', { name: 'Set category for selected', exact: true }).click()
      await page.getByRole('listbox', { name: 'Set category for selected' }).getByRole('option', { name: 'Groceries', exact: true }).click()
      await expect(page.getByRole('status')).toContainText('1 transaction moved to Groceries.')
      expect(writes).toEqual(['POST /transactions/bulk-edit'])
      await expect(table.getByRole('checkbox')).toHaveCount(0)
      await expect(bar).toHaveCount(0)
      await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeVisible()
      await expect(triggerFor(page, 'QA Uncategorized')).toHaveText('Groceries')
      await checkStrip(page, 'QA Uncategorized', [132, 204, 22, 255], 'light', `${name}-after-bulk`)
      await page.screenshot({ path: path.join(dir, `${name}-light-after-bulk.png`) })
      await expectNoOverflow(page)
      await expectNoClipping(page, `${name} after bulk edit`)
    }
  })

  test('edits, filters and rows keep working with the new labels', async ({ page }) => {
    test.setTimeout(60_000)
    await mockApp(page)
    await page.addInitScript(() => localStorage.setItem('offbook.theme', 'light'))
    await page.setViewportSize({ width: 393, height: 852 })
    await page.goto('/transactions')
    await showAllTime(page)
    await expect(rowByLabel(page, 'QA Uncategorized')).toBeVisible()

    // Pick a category: text and strip color update together and the list closes.
    const trigger = triggerFor(page, 'QA Uncategorized')
    await trigger.click()
    const list = page.getByRole('listbox', { name: 'Category for QA Uncategorized' })
    await expect(list).toBeVisible()
    await list.getByRole('option', { name: 'Groceries', exact: true }).click()
    await expect(list).toBeHidden()
    await expect(triggerFor(page, 'QA Uncategorized')).toHaveText('Groceries')
    await checkStrip(page, 'QA Uncategorized', [132, 204, 22, 255], 'light', 'after-pick')
    await triggerFor(page, 'QA Uncategorized').click()
    await expect(list).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(list).toBeHidden()

    // Split, tags and whole-row open still work.
    await rowByLabel(page, 'QA Split').getByRole('button', { name: 'Edit split for QA Split' }).click()
    await expect(page.getByRole('dialog', { name: 'Split QA Split' })).toBeVisible()
    await page.getByRole('dialog', { name: 'Split QA Split' }).getByRole('button', { name: 'Cancel' }).click()
    await expect(rowByLabel(page, 'QA Cafe Blue').getByRole('button', { name: 'Show transactions tagged reimbursable' })).toBeVisible()
    await rowByLabel(page, 'QA Cafe Long').getByRole('button', { name: 'Open QA Cafe Long' }).click()
    const drawer = page.getByRole('dialog', { name: 'Transaction QA Cafe Long' })
    await expect(drawer).toBeVisible()
    await expect(drawer.getByText(LONG_ACCOUNT, { exact: true })).toBeVisible()
    await drawer.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(drawer).toBeHidden()

    // Narrow to one account through the filters: no repeated name per row...
    await page.getByRole('button', { name: 'Filters', exact: true }).click()
    const filters = page.getByRole('dialog', { name: 'Filters' })
    await filters.getByLabel('Account').selectOption('2')
    await filters.getByRole('button', { name: /^Show/ }).click()
    const header = page.getByRole('region', { name: `Account ${LONG_ACCOUNT}` })
    await expect(header).toBeVisible()
    const table = page.locator('[role="table"][aria-label="Transactions"]')
    await expect(table.getByText(LONG_ACCOUNT, { exact: true })).toHaveCount(0)
    await expect(table.getByText(`· ${LONG_ACCOUNT}`, { exact: true })).toHaveCount(0)
    await expect(page.getByRole('columnheader', { name: 'Account', exact: true })).toBeHidden()
    await checkStrip(page, 'QA Cafe Long', [168, 85, 247, 255], 'light', 'single-account')

    // ...and clearing restores exactly one visible account mark per row.
    await header.getByRole('button', { name: 'All accounts' }).click()
    await expect(rowByLabel(page, 'QA Cafe Blue')).toBeVisible()
    await checkRowLabel(page, 'QA Cafe Blue', 'Blue Checking', false, 'cleared-phone')
    // Tag buttons still filter the list.
    await rowByLabel(page, 'QA Cafe Blue').getByRole('button', { name: 'Show transactions tagged reimbursable' }).click()
    await expect(rowByLabel(page, 'QA Cafe Blue')).toBeVisible()
    await expect(rowByLabel(page, 'QA Cafe Long')).toHaveCount(0)
    await expectNoOverflow(page)
  })

  test('account pages and holding activity keep #675: no repeated account name in rows', async ({ page }) => {
    await mockApp(page)
    await page.addInitScript(() => localStorage.setItem('offbook.theme', 'light'))
    await page.setViewportSize({ width: 1280, height: 900 })

    await page.goto('/accounts/1')
    await expect(rowByLabel(page, 'QA Cafe Blue')).toBeVisible()
    const accountTable = page.locator('[role="table"][aria-label="Transactions"]')
    await expect(accountTable).toBeVisible()
    await expect(accountTable.getByText('Blue Checking', { exact: true })).toHaveCount(0)
    await expect(accountTable.getByText('· Blue Checking', { exact: true })).toHaveCount(0)
    await expect(page.getByRole('columnheader', { name: 'Account', exact: true })).toBeHidden()
    await checkStrip(page, 'QA Cafe Blue', [234, 179, 8, 255], 'light', 'account-page')
    await expect(accountTable.getByRole('checkbox')).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeVisible()

    await page.goto('/accounts/3/holdings/2')
    await expect(rowByLabel(page, 'Sell SYN')).toBeVisible()
    const assetTable = page.locator('[role="table"][aria-label="Transactions"]')
    await expect(assetTable).toBeVisible()
    await expect(assetTable.getByText(BROKERAGE, { exact: true })).toHaveCount(0)
    await expect(assetTable.getByText(`· ${BROKERAGE}`, { exact: true })).toHaveCount(0)
    await expect(assetTable.getByText('Investment Sells', { exact: true })).toBeVisible()
    await checkStrip(page, 'Sell SYN', [124, 58, 237, 255], 'light', 'asset-page')
  })
})
