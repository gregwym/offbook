import { mkdirSync } from 'node:fs'
import path from 'node:path'
import { expect, test, type Locator, type Page, type Route, type TestInfo } from '@playwright/test'
import { contrastViolations, expectNoClipping, expectNoOverflow } from '../fixtures/layout.mjs'
import { chooseCategory } from '../fixtures/categoryPicker.mjs'

// Synthetic data only: every API request is intercepted so Chromium renders
// the real build without a backend or production accounts. Seven paired sells
// and thirty ordinary flows mirror the mixed page this rule is for.

const now = '2026-01-01T00:00:00Z'
const SEARCH = 'award release'
const BROKERAGE = 'Synthetic Brokerage'
const CHECKING = 'Synthetic Checking'

function account(id: number, name: string, type: string, extra: Record<string, unknown> = {}) {
  return {
    id, user_id: 1, name, institution_slug: 'manual', account_type: type, currency: 'USD',
    primary_quote_asset_id: 1, balance: '2000.00', balance_complete: true, unpriced_assets: [], last_four: '0000',
    plaid_account_id: null, plaid_item_id: null, is_active: true, created_at: now, updated_at: now,
    last_sync_status: null, last_synced_at: null, last_sync_error: null, last_observed_at: null,
    last_observed_source: null, last_observed_balance: null, needs_attention: false, ...extra,
  }
}

const accounts = [
  account(1, CHECKING, 'checking'),
  account(2, BROKERAGE, 'investment', {
    positions: [{ asset_id: 2, symbol: 'DEMO', kind: 'equity', quantity: '28', value: '350.00' }],
  }),
]

function asset(id: number, symbol: string, kind: string, precision: number) {
  return {
    id, symbol, kind, display_name: symbol, quote_currency_asset_id: null, precision, created_at: now, updated_at: now,
  }
}

const assets = [asset(1, 'USD', 'fiat', 2), asset(2, 'DEMO', 'equity', 4)]

function category(id: number, name: string, slug: string) {
  return {
    id, parent_id: null, name, slug, icon: null, color: null, is_system: true, created_at: now, updated_at: now,
  }
}

const categories = [category(1, 'Groceries', 'groceries'), category(4, 'Investment Sells', 'investment-sells')]

function tx(id: number, description: string, extra: Record<string, unknown> = {}) {
  return {
    id, user_id: 1, account_id: 2, asset_id: 1, category_id: 1, kind: 'flow', amount: '-10.25',
    description, description_clean: null, merchant_name: null, csv_display_name: null,
    transaction_date: '2026-11-01', posted_date: '2026-11-01', source: 'plaid',
    categorization_method: 'manual', transfer_pair_id: null, notes: null, pending: false, tags: [],
    hidden_at: null, created_at: now, updated_at: now, ...extra,
  }
}

function sellPair(index: number) {
  const securityID = 7000 + index * 2
  const cashID = securityID + 1
  const description = 'Sale of remaining DEMO shares from award release'
  return [
    tx(securityID, description, {
      asset_id: 2, kind: 'trade_leg', category_id: 4, amount: `-${index}.25`,
      transaction_date: '2026-11-15', posted_date: '2026-11-15', transfer_pair_id: cashID,
    }),
    tx(cashID, description, {
      kind: 'trade_leg', category_id: 4, amount: `${index * 100}.00`,
      transaction_date: '2026-11-15', posted_date: '2026-11-15', transfer_pair_id: securityID,
    }),
  ]
}

function seedTransactions() {
  return [
    ...Array.from({ length: 7 }, (_, i) => sellPair(i + 1)).flat(),
    ...Array.from({ length: 30 }, (_, i) => tx(8001 + i, `DEMO award release ${String(i + 1).padStart(2, '0')}`, {
      amount: i % 2 === 0 ? `-${10 + i}.25` : `${40 + i}.00`,
    })),
  ]
}

const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

async function mockApp(page: Page, seed = seedTransactions(), options: {
  delaySearch?: (search: string) => Promise<void>
} = {}) {
  const state = seed.map((t) => ({ ...t }))
  const writes: string[] = []
  const bulkBodies: { ids: number[]; category_id?: number }[] = []

  await page.route('**/api/v1/**', async (route) => {
    const req = route.request()
    const pathname = new URL(req.url()).pathname.replace(/^\/api\/v1/, '')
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
    if (pathname === '/transactions/tags') return json(route, { data: [], total: 0 })
    const accountMatch = pathname.match(/^\/accounts\/(\d+)$/)
    if (accountMatch) return json(route, { data: accounts.find((a) => a.id === Number(accountMatch[1])) })

    if (pathname === '/transactions' && method === 'GET') {
      if (query.has('unsettled')) return json(route, { data: [], total: 0 })
      const rawSearch = query.get('search') ?? ''
      await options.delaySearch?.(rawSearch)
      const search = rawSearch.toLowerCase()
      const categoryID = query.get('category_id')
      const assetID = query.get('asset_id')
      const from = query.get('from')
      const to = query.get('to')
      const matched = state.filter((row) => {
        if (search && ![row.description, row.merchant_name, row.csv_display_name]
          .some((value) => String(value ?? '').toLowerCase().includes(search))) return false
        if (query.get('account_id') && String(row.account_id) !== query.get('account_id')) return false
        if (assetID && String(row.asset_id) !== assetID) return false
        if (categoryID === 'null' && row.category_id != null) return false
        if (categoryID && categoryID !== 'null' && String(row.category_id ?? '') !== categoryID) return false
        if (from && String(row.transaction_date) < from) return false
        if (to && String(row.transaction_date) > to) return false
        return true
      })
      const activityKey = (row: typeof state[number]) =>
        row.kind === 'trade_leg' && row.transfer_pair_id != null ? Math.max(row.id, row.transfer_pair_id) : row.id
      const groups = new Map<number, typeof state>()
      for (const row of matched) {
        const key = activityKey(row)
        groups.set(key, [...(groups.get(key) ?? []), row])
      }
      const byID = new Map(state.map((row) => [row.id, row]))
      const offset = Number(query.get('offset') ?? 0)
      const limit = Number(query.get('limit') ?? 50)
      const pageRows = [...groups.values()].slice(offset, offset + limit).flat().map((row) => {
        if (!assetID || row.kind !== 'trade_leg' || row.transfer_pair_id == null) return row
        const partner = byID.get(row.transfer_pair_id)
        return partner ? { ...row, trade_partner: partner } : row
      })
      return json(route, { data: pageRows, total: groups.size })
    }

    if (pathname === '/transactions/bulk-edit' && method === 'POST') {
      const body = req.postDataJSON() as { ids: number[]; category_id?: number }
      bulkBodies.push(body)
      return json(route, { data: { updated: body.ids.length, skipped_split: 0, receipt_id: bulkBodies.length } })
    }

    if (method === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })

  return { state, writes, bulkBodies }
}

function rowByAction(page: Page, label: string) {
  return page.getByRole('row').filter({ has: page.getByRole('button', { name: `Open ${label}`, exact: true }) })
}

function tradeRows(page: Page) {
  return page.getByRole('row').filter({ has: page.getByRole('button', { name: 'Open Sell DEMO', exact: true }) })
}

async function setTheme(page: Page, theme: 'light' | 'dark') {
  await page.evaluate((next) => {
    localStorage.setItem('offbook.theme', next)
    document.documentElement.classList.toggle('dark', next === 'dark')
    document.documentElement.style.colorScheme = next
  }, theme)
}

async function boxOf(locator: Locator) {
  await expect(locator).toBeVisible()
  const box = await locator.boundingBox()
  expect(box, 'element is rendered').not.toBeNull()
  return box!
}

async function snapshot(page: Page, testInfo: TestInfo, name: string) {
  const dir = process.env.SEARCH_SCREENSHOT_DIR ?? path.resolve('reports', 'transaction-search')
  mkdirSync(dir, { recursive: true })
  const file = path.join(dir, `${name}.png`)
  await page.screenshot({ path: file })
  await testInfo.attach(name, { path: file, contentType: 'image/png' })
}

const modes = [
  { name: 'desktop', viewport: { width: 1280, height: 900 }, theme: 'light' as const },
  { name: 'narrow-dark', viewport: { width: 402, height: 874 }, theme: 'dark' as const },
  { name: 'phone', viewport: { width: 390, height: 844 }, theme: 'light' as const },
]

async function showAllTime(page: Page) {
  await page.getByRole('button', { name: /^Transaction period: / }).click()
  await page.getByRole('dialog', { name: 'Transaction period' }).getByRole('button', { name: 'All time', exact: true }).click()
}

test.describe('transaction search reasons and selection scope', () => {
  test('shows why each row matches and counts only selectable flows in all views', async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    const api = await mockApp(page)

    for (const mode of modes) {
      const where = mode.name
      await page.setViewportSize(mode.viewport)
      await page.goto('/transactions')
      await setTheme(page, mode.theme)
      await showAllTime(page)
      await expect(page.getByText('37 transactions')).toBeVisible()
      await expect(tradeRows(page)).toHaveCount(7)
      await expect(page.locator('[data-search-match]')).toHaveCount(0)
      await expect(page.locator('nav[aria-label="Main"]').locator('visible=true')).toHaveCount(1)

      const flowRow = rowByAction(page, 'DEMO award release 01')
      const baselineFlow = await flowRow.evaluate((el) => el.getBoundingClientRect().height)
      const baselineTrade = await tradeRows(page).first().evaluate((el) => el.getBoundingClientRect().height)
      await snapshot(page, testInfo, `${where}-list-before`)

      // Pick the days, narrow to the seven trades only, then clear the filter.
      await page.getByRole('button', { name: /^Transaction period: / }).click()
      await page.getByRole('dialog', { name: 'Transaction period' }).getByRole('button', { name: 'Custom', exact: true }).click()
      const days = page.getByRole('dialog', { name: 'Custom period' })
      await expect(days).toBeVisible()
      await expectNoOverflow(page)
      await days.getByLabel('From').fill('2026-11-15')
      await days.getByLabel('To').fill('2026-11-30')
      await days.getByRole('button', { name: 'Apply', exact: true }).click()
      await expect(days).toBeHidden()
      await expect(page.getByText('DEMO award release 01')).toHaveCount(0)
      await expect(tradeRows(page)).toHaveCount(7)
      await expect(page.getByRole('button', { name: 'Select', exact: true })).toHaveCount(0)
      await expect(page.getByRole('checkbox')).toHaveCount(0)
      await showAllTime(page)
      await expect(page.getByText('DEMO award release 01')).toBeVisible()
      await expect(page.getByText('37 transactions')).toBeVisible()

      // Search: paired sells quote their hidden description once; ordinary
      // rows whose titles already show the term add no snippet.
      const search = page.getByRole('searchbox', { name: 'Search' })
      await search.fill(SEARCH)
      await expect(page.locator('[data-search-match]')).toHaveCount(7)
      await expect(tradeRows(page)).toHaveCount(7)
      for (let i = 0; i < 7; i += 1) {
        const row = tradeRows(page).nth(i)
        const snippet = row.locator('[data-search-match]')
        await expect(snippet).toHaveCount(1)
        await expect(snippet).toContainText(SEARCH)
        await expect(row).toContainText('Sell DEMO')
        await expect(row.locator('[role="cell"].text-right')).toContainText(/DEMO/)
        await expect(row.locator('[role="cell"].text-right')).toContainText(/\$/)
        await expect(row.locator('time')).toBeVisible()
        const box = await boxOf(snippet)
        const rowBox = await boxOf(row)
        expect(box.x, `${where}: snippet starts inside row`).toBeGreaterThanOrEqual(rowBox.x - 1)
        expect(box.x + box.width, `${where}: snippet stays inside row`).toBeLessThanOrEqual(rowBox.x + rowBox.width + 1)
        expect(await snippet.evaluate((el) => el.scrollWidth <= el.clientWidth + 1), `${where}: snippet shows the full hit`).toBe(true)
      }
      for (const label of ['DEMO award release 01', 'DEMO award release 30']) {
        await expect(rowByAction(page, label).locator('[data-search-match]')).toHaveCount(0)
        await expect(rowByAction(page, label)).toContainText(label)
      }
      const matchedTrade = await tradeRows(page).first().evaluate((el) => el.getBoundingClientRect().height)
      expect(matchedTrade, `${where}: snippet adds a line to the matching row`).toBeGreaterThan(baselineTrade)
      await expectNoOverflow(page)
      await expectNoClipping(page, `${where} after search`)
      await snapshot(page, testInfo, `${where}-search-after`)

      // Selection: only the 30 editable flows have boxes; the header reports
      // the mixed state and the bar names both page counts.
      await page.getByRole('button', { name: 'Select', exact: true }).click()
      const bar = page.getByRole('region', { name: 'Bulk actions' })
      await expect(bar).toContainText('0 selected of 30 selectable on this page')
      const selectAll = page.getByRole('checkbox', { name: 'Select all 30 selectable transactions on this page' })
      await expect(selectAll).toBeVisible()
      await expect(page.getByRole('checkbox')).toHaveCount(31)
      for (let i = 0; i < 7; i += 1) await expect(tradeRows(page).nth(i).getByRole('checkbox')).toHaveCount(0)
      await selectAll.check()
      await expect(bar).toContainText('30 selected of 30 selectable on this page')
      await page.getByRole('checkbox', { name: 'Select DEMO award release 01', exact: true }).uncheck()
      await expect(bar).toContainText('29 selected of 30 selectable on this page')
      await expect(selectAll).toHaveAttribute('aria-checked', 'mixed')
      expect(await selectAll.evaluate((el) => (el as HTMLInputElement).indeterminate)).toBe(true)
      await selectAll.check()
      await expect(bar).toContainText('30 selected of 30 selectable on this page')
      await expect(selectAll).toBeChecked()
      await expectNoClipping(page, `${where} selecting`)
      await snapshot(page, testInfo, `${where}-search-selected`)

      // Cancel drops the whole selection without writing; re-entering starts clean.
      const writesBeforeCancel = api.writes.length
      await page.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(page.getByRole('checkbox')).toHaveCount(0)
      await expect(bar).toHaveCount(0)
      expect(api.writes.length, `${where}: Cancel writes nothing`).toBe(writesBeforeCancel)
      await page.getByRole('button', { name: 'Select', exact: true }).click()
      await expect(bar).toContainText('0 selected of 30 selectable on this page')
      await page.getByRole('checkbox', { name: 'Select all 30 selectable transactions on this page' }).check()

      // Simulated bulk edit: the request has no sold rows and no unchecked flow.
      const before = api.bulkBodies.length
      await page.getByRole('checkbox', { name: 'Select DEMO award release 30', exact: true }).uncheck()
      await expect(bar).toContainText('29 selected of 30 selectable on this page')
      await chooseCategory(bar, 'Set category for selected', 'Groceries')
      await expect.poll(() => api.bulkBodies.length).toBe(before + 1)
      const sent = api.bulkBodies[before].ids
      expect(sent).toEqual(Array.from({ length: 29 }, (_, i) => 8001 + i))
      expect(sent).not.toContain(8030)
      expect(sent.some((id) => id >= 7001 && id <= 7014)).toBe(false)
      await expect(page.getByRole('status')).toContainText('29 transactions moved to Groceries.')
      await page.getByRole('button', { name: 'Dismiss' }).click()
      await expect(page.getByRole('checkbox')).toHaveCount(0)

      // Clearing search restores ordinary rows, heights and no snippet.
      await search.fill('')
      await expect(page.locator('[data-search-match]')).toHaveCount(0)
      await expect(page.getByText('37 transactions')).toBeVisible()
      await expect(rowByAction(page, 'DEMO award release 01')).toBeVisible()
      const restoredFlow = await rowByAction(page, 'DEMO award release 01').evaluate((el) => el.getBoundingClientRect().height)
      const restoredTrade = await tradeRows(page).first().evaluate((el) => el.getBoundingClientRect().height)
      expect(Math.abs(restoredFlow - baselineFlow), `${where}: flow row height restored`).toBeLessThan(1)
      expect(Math.abs(restoredTrade - baselineTrade), `${where}: trade row height restored`).toBeLessThan(1)
      await snapshot(page, testInfo, `${where}-list-cleared`)

      // The same rule serves the account and one-asset lists; the latter has
      // trades only and keeps bulk selection out.
      await page.goto('/accounts/2')
      await setTheme(page, mode.theme)
      await expect(page.getByRole('heading', { name: /Transactions 37/ })).toBeVisible()
      await page.getByRole('searchbox', { name: 'Search' }).fill(SEARCH)
      await expect(page.locator('[data-search-match]')).toHaveCount(7)
      await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeVisible()
      await snapshot(page, testInfo, `${where}-account-search`)

      await page.goto('/accounts/2/holdings/2')
      await setTheme(page, mode.theme)
      await expect(page.getByRole('heading', { name: 'DEMO', exact: true })).toBeVisible()
      await page.getByRole('searchbox', { name: 'Search' }).fill(SEARCH)
      await expect(page.locator('[data-search-match]')).toHaveCount(7)
      await expect(tradeRows(page)).toHaveCount(7)
      await expect(page.getByRole('button', { name: 'Select', exact: true })).toHaveCount(0)
      await expect(page.getByRole('checkbox')).toHaveCount(0)
      await expectNoOverflow(page)
      await snapshot(page, testInfo, `${where}-asset-search`)
    }
  })

  test('long titles, hidden originals, amounts and the phone bottom bar stay readable', async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    const longTitle = 'Example unusually long ordinary merchant title with many extra words before award release'
    const rows = [
      ...sellPair(1),
      tx(8101, 'unrelated groceries', { merchant_name: longTitle, amount: '-1234567.89' }),
      tx(8102, 'Original bank narrative with a long descriptive prefix before award release and trailing reference text', {
        merchant_name: 'Renamed Merchant', description_clean: 'Cleaned copy', amount: '-987.65',
      }),
      tx(8103, 'RAW CSV narrative containing award release', {
        csv_display_name: 'Readable CSV Label', description_clean: 'Cleaned CSV row', amount: '+2000.00',
      }),
    ]
    await mockApp(page, rows)

    for (const mode of modes) {
      const where = `${mode.name}-long`
      await page.setViewportSize(mode.viewport)
      await page.goto('/transactions')
      await setTheme(page, mode.theme)
      await showAllTime(page)
      await page.getByRole('searchbox', { name: 'Search' }).fill(SEARCH)
      await expect(page.locator('[data-search-match]')).toHaveCount(4)
      await expect(tradeRows(page)).toHaveCount(1)
      for (const row of await page.locator('[role="table"] [role="row"]').filter({ has: page.locator('[data-search-match]') }).all()) {
        const snippet = row.locator('[data-search-match]')
        await expect(snippet).toBeVisible()
        await expect(snippet).toContainText(SEARCH)
        const box = await boxOf(snippet)
        const rowBox = await boxOf(row)
        expect(box.x, `${where}: snippet starts inside row`).toBeGreaterThanOrEqual(rowBox.x - 1)
        expect(box.x + box.width, `${where}: snippet stays inside row`).toBeLessThanOrEqual(rowBox.x + rowBox.width + 1)
        const amountBox = await boxOf(row.locator('[role="cell"].text-right'))
        expect(amountBox.x + amountBox.width, `${where}: amount stays inside row`).toBeLessThanOrEqual(rowBox.x + rowBox.width + 1)
      }
      await expect(rowByAction(page, 'unrelated groceries').locator('[data-search-match]')).toContainText(SEARCH)
      await expect(rowByAction(page, 'Original bank narrative with a long descriptive prefix before award release and trailing reference text').locator('[data-search-match]')).toContainText(SEARCH)
      await expect(rowByAction(page, 'RAW CSV narrative containing award release')).toContainText('Readable CSV Label')
      await expectNoOverflow(page)
      await expectNoClipping(page, where)
      expect(await contrastViolations(page), `${where}: text contrast`).toEqual([])

      if (mode.viewport.width < 736) {
        await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight))
        const navBox = await boxOf(page.locator('nav[aria-label="Main"].fixed'))
        const lastRowBox = await boxOf(page.locator('[role="table"] [role="row"]').last())
        expect(lastRowBox.y + lastRowBox.height, `${where}: last row clears the bottom bar`).toBeLessThanOrEqual(navBox.y + 1)
      }
      await snapshot(page, testInfo, `${where}-after-search`)
    }
  })

  test('follows the rendered title width and removes the repeated hit when the title fits', async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    const term = 'renewal'
    const shortTitle = 'Monthly subscription account notices renewal'
    const longTitle = `Example unusually long ordinary merchant title with many extra words before ${term} near the end`
    await mockApp(page, [
      tx(9001, 'groceries monthly', { merchant_name: shortTitle, amount: '-25.44' }),
      tx(9002, 'groceries long', { merchant_name: longTitle, amount: '-35.00' }),
    ])

    for (const mode of modes) {
      const where = `${mode.name}-title`
      await page.setViewportSize(mode.viewport)
      await page.goto('/transactions')
      await setTheme(page, mode.theme)
      await showAllTime(page)
      await page.getByRole('searchbox', { name: 'Search' }).fill(term)
      await expect(page.getByText('2 transactions')).toBeVisible()

      const shortRow = rowByAction(page, 'groceries monthly')
      const longRow = rowByAction(page, 'groceries long')
      const title = shortRow.locator('div.truncate.font-semibold')
      await expect(title).toHaveText(shortTitle)
      await page.evaluate(() => document.fonts.ready)
      const layout = await title.evaluate((el) => ({
        fits: el.scrollWidth <= el.clientWidth + 1,
        clientWidth: el.clientWidth,
        scrollWidth: el.scrollWidth,
      }))
      if (mode.name === 'desktop') expect(layout.fits, `${where}: desktop shows the full title`).toBe(true)
      if (layout.fits) {
        await expect(shortRow.locator('[data-search-match]')).toHaveCount(0)
      } else {
        await expect(shortRow.locator('[data-search-match]')).toHaveCount(1)
        await expect(shortRow.locator('[data-search-match]')).toContainText(term)
      }
      await expect(longRow.locator('[data-search-match]')).toHaveCount(1)
      await expect(longRow.locator('[data-search-match]')).toContainText(term)
      await expectNoOverflow(page)
      await snapshot(page, testInfo, `${where}-measured`)

      if (mode.name === 'desktop') {
        // The same row follows its real width: clipping the title at phone
        // width needs the reason, and widening again removes the duplicate.
        await page.setViewportSize({ width: 390, height: 844 })
        await expect.poll(async () => title.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(false)
        await expect(shortRow.locator('[data-search-match]')).toHaveCount(1)
        await expect(shortRow.locator('[data-search-match]')).toContainText(term)
        await page.setViewportSize({ width: 1280, height: 900 })
        await expect(shortRow.locator('[data-search-match]')).toHaveCount(0)
      }
    }
  })

  test('keeps the old reason while narrowing loads and quotes only returned asset legs', async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    const rows = [
      tx(9101, 'BANK NARRATIVE award settlement tail', { merchant_name: 'Renamed merchant', amount: '-11.00' }),
      tx(9102, 'BANK NARRATIVE escrow release tail', { merchant_name: 'Another renamed merchant', amount: '-12.00' }),
      tx(9201, 'SECURITY ONLY award release', {
        account_id: 2, asset_id: 2, kind: 'trade_leg', category_id: 4, amount: '-1',
        transaction_date: '2026-11-15', posted_date: '2026-11-15', transfer_pair_id: 9202,
      }),
      tx(9202, 'CASH PARTNER award release', {
        account_id: 2, asset_id: 1, kind: 'trade_leg', category_id: 4, amount: '100.00',
        transaction_date: '2026-11-15', posted_date: '2026-11-15', transfer_pair_id: 9201,
      }),
    ]
    let pending: { search: string; promise: Promise<void>; seen: () => void } | null = null
    await mockApp(page, rows, {
      delaySearch: async (search) => {
        if (pending && search === pending.search) {
          pending.seen()
          await pending.promise
        }
      },
    })

    for (const mode of modes) {
      const where = `${mode.name}-pending`
      let release!: () => void
      let seen!: () => void
      const promise = new Promise<void>((resolve) => { release = resolve })
      const waited = new Promise<void>((resolve) => { seen = resolve })
      pending = { search: 'escrow release', promise, seen }
      try {
        await page.setViewportSize(mode.viewport)
        await page.goto('/transactions')
        await setTheme(page, mode.theme)
        await showAllTime(page)
        const search = page.getByRole('searchbox', { name: 'Search' })
        await search.fill('award settlement')
        const oldRow = rowByAction(page, 'BANK NARRATIVE award settlement tail')
        await expect(oldRow).toBeVisible()
        await expect(oldRow.locator('[data-search-match]')).toHaveCount(1)
        await expect(oldRow.locator('[data-search-match]')).toContainText('award settlement')

        await search.fill('escrow release')
        await waited
        // While the narrower result is loading the old row stays, with its own reason.
        await expect(oldRow).toBeVisible()
        await expect(oldRow.locator('[data-search-match]')).toHaveCount(1)
        await expect(oldRow.locator('[data-search-match]')).toContainText('award settlement')
        await expect(oldRow.locator('[data-search-match]')).not.toContainText('escrow release')
        release()
        await expect(oldRow).toHaveCount(0)
        const newRow = rowByAction(page, 'BANK NARRATIVE escrow release tail')
        await expect(newRow).toBeVisible()
        await expect(newRow.locator('[data-search-match]')).toContainText('escrow release')
        await expect(newRow.locator('[data-search-match]')).not.toContainText('award settlement')
      } finally {
        release()
      }
      pending = null
      await expectNoOverflow(page)

      await page.goto('/accounts/2/holdings/2')
      await setTheme(page, mode.theme)
      await page.getByRole('searchbox', { name: 'Search' }).fill('award release')
      const trade = tradeRows(page)
      await expect(trade).toHaveCount(1)
      await expect(trade.locator('[data-search-match]')).toHaveCount(1)
      await expect(trade.locator('[data-search-match]')).toContainText('SECURITY ONLY award release')
      await expect(trade).not.toContainText('CASH PARTNER award release')
      await expect(trade).toContainText('DEMO')
      await expect(trade).toContainText('$')
      await expect(page.getByRole('checkbox')).toHaveCount(0)
      await expectNoOverflow(page)
      await snapshot(page, testInfo, `${where}-asset`)
    }
  })
})
