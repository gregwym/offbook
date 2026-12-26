import { expect, test, type Page } from '@playwright/test'
import pg from 'pg'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { qaDatabaseURL } from '../fixtures/env.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, savePrice, signin, withQAClient } from '../fixtures/state.mjs'
import { syntheticEquityStatementPDF } from '../fixtures/equity-statement.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'

const mockURL = process.env.QA_AI_MOCK_URL ?? 'http://localhost:18001'
const accountName = 'QA Equity Plan'

async function resetMock() {
  const res = await fetch(`${mockURL}/control/reset`, { method: 'POST' })
  if (!res.ok) throw new Error(`mock reset: HTTP ${res.status}`)
}

async function mockStats(): Promise<{ count: number }> {
  const res = await fetch(`${mockURL}/control/stats`)
  if (!res.ok) throw new Error(`mock stats: HTTP ${res.status}`)
  return res.json() as Promise<{ count: number }>
}

async function openImport(page: Page) {
  await page.goto('/accounts')
  await accountAction(page, 'Import transactions', accountName)
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  return dialog
}

test('an equity plan Account Summary is read locally and its holdings show', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `equity-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite })
  const lock = new pg.Client({ connectionString: qaDatabaseURL() })
  await lock.connect()
  await lock.query('SELECT pg_advisory_lock(960960)')
  try {
    await resetMock()
    await withQAClient(async (client) => {
      await client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id])
      await client.query('DELETE FROM ai_use_cases')
      await client.query('DELETE FROM ai_connections')
    })
    const cookie = await signin(user.email, user.password)
    const conn = await call(cookie, 'POST', '/ai/connections', {
      name: 'QA Synthetic Mock', protocol: 'openai', endpoint: 'http://ai-mock:8099/v1', api_key: 'qa-synthetic-key',
    })
    await call(cookie, 'PUT', '/ai/use-cases/statement_extraction', {
      connection_id: conn.data.id, model: 'gpt-6-luna', effort: 'high',
    })
    await call(cookie, 'POST', '/assets/ensure', { symbol: 'ACME', kind: 'equity', display_name: 'ACME' })
    await savePrice({ symbol: 'ACME', kind: 'equity', price: '70.00' })
    const account = await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    const accountID = account.data.id as number
    await signIn(page, user.email, user.password)

    for (const entry of ['accounts', 'reconciliation'] as const) {
      // Both the account menu and the reconciliation page reach the same Import.
      if (entry === 'accounts') {
        await page.goto('/accounts')
        await accountAction(page, 'Import transactions', accountName)
      } else {
        await page.goto(`/accounts/${accountID}/reconciliation`)
        await page.getByRole('button', { name: 'Import statement' }).click()
      }
      const dialog = page.getByRole('dialog')
      await expect(dialog).toBeVisible()
      await dialog.getByLabel('File', { exact: true }).setInputFiles({
        name: 'synthetic-equity-summary.pdf', mimeType: 'application/pdf', buffer: syntheticEquityStatementPDF(),
      })
      await expect(dialog.getByText('Send to this destination')).toBeVisible()
      await dialog.getByRole('button', { name: 'Send & preview' }).click()
      await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
      await expect(dialog.getByLabel('Symbol for ACME')).toHaveValue('ACME')
      await expect(dialog.getByText('Unvested 15').first()).toBeVisible()
      await expect(dialog.getByRole('button', { name: /^(Save statement|Import 5 new)$/ })).toBeDisabled()
      await expectNoOverflow(page)
      expect((await mockStats()).count, 'the local reader made no paid AI call').toBe(0)
      await dialog.getByRole('button', { name: 'Discard preview' }).click()
      await expect(dialog.getByText('Preview discarded. Nothing was posted to your ledger.')).toBeVisible()
      await dialog.getByRole('button', { name: 'Close', exact: true }).last().click()
      await expect(page.getByRole('dialog')).toBeHidden()
    }

    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles({
      name: 'synthetic-equity-summary.pdf', mimeType: 'application/pdf', buffer: syntheticEquityStatementPDF(),
    })
    await dialog.getByRole('button', { name: 'Send & preview' }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    // The account is new, so the owner confirms once that ACME is the ticker.
    await dialog.getByRole('button', { name: 'Use this ticker' }).click()
    await expect(dialog.getByText('ACME → ACME')).toBeVisible()
    await expect(dialog.getByRole('button', { name: /^(Save statement|Import 5 new)$/ })).toBeEnabled()
    await dialog.getByRole('button', { name: /^(Save statement|Import 5 new)$/ }).click()
    await expect(page.getByRole('dialog')).toBeHidden()
    expect((await mockStats()).count).toBe(0)

    const txns = await call(cookie, 'GET', '/transactions?limit=50')
    const descriptions = (txns.data as { description: string }[]).map((t) => t.description)
    expect(descriptions.some((d) => d.includes('Release (RB12345678)'))).toBe(true)
    expect(descriptions.some((d) => d.includes('Dividend (Cash)'))).toBe(true)
    expect(descriptions.some((d) => d.includes('ESPP Purchase'))).toBe(true)

    await page.goto(`/accounts/${accountID}`)
    await expect(page.getByText(/Release \(RB12345678\)/).first()).toBeVisible()
    await expectNoOverflow(page)
    await page.goto(`/accounts/${accountID}/holdings`)
    await expect(page.getByText('ACME').first()).toBeVisible()
    // Owned stocks and RSUs are two sections, and only the first adds up to the balance.
    const stocks = page.getByRole('rowgroup', { name: 'Stocks' }).getByRole('row', { name: /ACME/ })
    await expect(stocks.getByText(/^35( units)?$/).filter({ visible: true })).toBeVisible()
    await expect(stocks).toContainText('$2,450.00')
    const rsus = page.getByRole('rowgroup', { name: 'RSUs' })
    await expect(rsus).toContainText('Not in your balance')
    await expect(rsus.getByText(/^15( units)?$/).filter({ visible: true })).toBeVisible()
    await expect(rsus).toContainText('$1,050.00')
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-holdings.png'), fullPage: true })
    await rsus.getByRole('link', { name: /ACME.*transactions/ }).click()
    await expect(page.getByLabel('Holding', { exact: true })).toContainText('RSUs, unvested')
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-asset.png'), fullPage: false })
    // The statement's own entries account for what it says has vested.
    await page.goto(`/accounts/${accountID}/reconciliation`)
    const compared = page.getByLabel('ACME ledger and report')
    await expect(compared).toContainText('35 vested shares')
    await expect(compared).toContainText('50 total · 15 unvested')
    await expect(compared).toContainText('Matched')
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-reconciliation.png'), fullPage: true })
    await page.goto('/investments')
    const portfolio = page.getByRole('region', { name: 'Holdings', exact: true })
    for (const [section, units, value] of [['Stocks', '35 shares', '$2,450.00'], ['RSUs', '15 shares', '$1,050.00']] as const) {
      const row = portfolio.getByRole('region', { name: section }).getByRole('button', { name: /ACME/ })
      await expect(row.getByText(units, { exact: true }).filter({ visible: true })).toBeVisible()
      await expect(row).toContainText(value)
    }
    await expectNoOverflow(page)
    await portfolio.screenshot({ path: testInfo.outputPath('equity-investments.png') })
    // 35 vested × $70 = 2,450; the 15 unvested units are not net worth.
    await page.goto('/insights')
    const netWorth = page.getByRole('region', { name: 'Net worth', exact: true })
    await expect(netWorth).toContainText('2,450.00')
    await expect(netWorth).not.toContainText('3,500.00')
    await expectNoOverflow(page)

    // A bank report with nothing vested yet: the balance is zero, and the grant still has its estimate.
    await withQAClient((client) => client.query(
      `UPDATE holding_vesting_evidence SET source = 'plaid', quantity = 35, vested_quantity = 0, vested_value = 0,
        unvested_quantity = 35, unknown_quantity = 0, state = 'complete', reason = '' WHERE account_id = $1`, [accountID]))
    await page.goto(`/accounts/${accountID}/holdings`)
    await expect(rsus.getByText(/^35( units)?$/).filter({ visible: true })).toBeVisible()
    await expect(rsus).toContainText('$2,450.00')
    await expect(page.getByRole('rowgroup', { name: 'Stocks' })).toHaveCount(0)
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-unvested-only.png'), fullPage: true })
  } finally {
    await resetMock().catch(() => undefined)
    await withQAClient(async (client) => {
      await client.query('DELETE FROM ai_use_cases')
      await client.query('DELETE FROM ai_connections')
    }).catch(() => undefined)
    await lock.query('SELECT pg_advisory_unlock(960960)').catch(() => undefined)
    await lock.end().catch(() => undefined)
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})

test('a duplicate equity statement re-reads locally without AI and adds no rows', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `equity-noai-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite })
  const lock = new pg.Client({ connectionString: qaDatabaseURL() })
  await lock.connect()
  await lock.query('SELECT pg_advisory_lock(960960)')
  const pdf = () => ({
    name: 'synthetic-equity-summary.pdf', mimeType: 'application/pdf', buffer: syntheticEquityStatementPDF('Example Holdings'),
  })
  try {
    await resetMock()
    await withQAClient(async (client) => {
      await client.query('DELETE FROM ai_use_cases')
      await client.query('DELETE FROM ai_connections')
    })
    const cookie = await signin(user.email, user.password)
    await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    await signIn(page, user.email, user.password)

    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles(pdf())
    await expect(dialog.getByRole('button', { name: /Send & preview/ })).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Preview PDF' }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    // The statement prints a company name, so the owner gives its ticker once.
    const symbol = dialog.getByLabel('Symbol for Example Holdings')
    await expect(symbol).toHaveValue('')
    await expect(dialog.getByRole('button', { name: /^(Save statement|Import 5 new)$/ })).toBeDisabled()
    const revised = page.waitForResponse((res) => /\/imports\/\d+\/commit$/.test(new URL(res.url()).pathname))
    await symbol.fill('ACME')
    await symbol.blur()
    expect((await revised).ok()).toBe(true)
    await expect(dialog.getByText('Example Holdings → ACME')).toBeVisible()
    await expectNoOverflow(page)
    await dialog.getByRole('button', { name: /^(Save statement|Import 5 new)$/ }).click()
    await expect(page.getByRole('dialog')).toBeHidden()
    expect((await call(cookie, 'GET', '/transactions?limit=50')).data as unknown[]).toHaveLength(5)
    expect((await mockStats()).count).toBe(0)

    const again = await openImport(page)
    await again.getByLabel('File', { exact: true }).setInputFiles(pdf())
    await again.getByRole('button', { name: 'Preview PDF' }).click()
    await expect(again.getByText(/You already imported this exact statement/)).toBeVisible()
    await again.locator('summary', { hasText: 'Extract again' }).click()
    await again.getByRole('button', { name: 'Extract again' }).click()
    await expect(again.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    await expect(again.getByText('0 new')).toBeVisible()
    await expect(again.getByText('as in your earlier import')).toBeVisible()
    const commit = again.getByRole('button', { name: /^(Save statement|Import 0 new)$/ })
    await expect(commit).toBeEnabled()
    const commitResponse = page.waitForResponse((res) =>
      res.request().method() === 'POST' && /\/imports\/\d+\/commit$/.test(new URL(res.url()).pathname))
    await commit.click()
    const committed = await commitResponse
    expect(committed.ok()).toBe(true)
    const body = await committed.json() as { data?: { inserted_count?: number } }
    expect(body.data?.inserted_count ?? 0).toBe(0)
    await expect(page.getByRole('dialog')).toBeHidden()
    expect((await call(cookie, 'GET', '/transactions?limit=50')).data as unknown[]).toHaveLength(5)
    expect((await mockStats()).count).toBe(0)
  } finally {
    await resetMock().catch(() => undefined)
    await withQAClient(async (client) => {
      await client.query('DELETE FROM ai_use_cases')
      await client.query('DELETE FROM ai_connections')
    }).catch(() => undefined)
    await lock.query('SELECT pg_advisory_unlock(960960)').catch(() => undefined)
    await lock.end().catch(() => undefined)
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})

test('releases that add up to one bank entry count once', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `equity-total-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite })
  try {
    const cookie = await signin(user.email, user.password)
    await call(cookie, 'POST', '/assets/ensure', { symbol: 'ACME', kind: 'equity', display_name: 'ACME' })
    const account = await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    const accountID = account.data.id as number
    // The bank reported all shares of the day at once.
    const bank = await withQAClient(async (client) => {
      const { rows } = await client.query(
        `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description)
         SELECT $1, $2, id, 'flow', 30, '2025-07-15', 'plaid', 'Distribution' FROM assets WHERE symbol = 'ACME' AND kind = 'equity' RETURNING id`,
        [user.id, accountID])
      return Number(rows[0].id)
    })
    await signIn(page, user.email, user.password)

    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles({
      name: 'synthetic-equity-summary.pdf', mimeType: 'application/pdf',
      buffer: syntheticEquityStatementPDF('ACME', '15', '35.000000', [15, 9, 6]),
    })
    await dialog.getByRole('button', { name: /Send & preview|Preview PDF/ }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    const ticker = dialog.getByRole('button', { name: 'Use this ticker' })
    if (await ticker.isVisible()) await ticker.click()
    const total = dialog.getByText(/^These lines add up to 30 ACME, which the bank already recorded on Jul 15, 2025\. The shares count once\.$/)
    await expect(total).toBeVisible()
    await expect(dialog.getByText('4 new', { exact: true })).toBeVisible()
    await total.scrollIntoViewIfNeeded()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-total.png') })
    await dialog.getByRole('button', { name: /^(Save statement|Import 4 new)$/ }).click()
    await expect(page.getByRole('dialog')).toBeHidden()

    const entries = (await call(cookie, 'GET', '/transactions?limit=50')).data as { id: number; transaction_date: string; symbol?: string }[]
    expect(entries.filter((entry) => entry.transaction_date.startsWith('2025-07-15')).map((entry) => entry.id)).toEqual([bank])
    // Each line keeps its original behind the bank's entry.
    const records = await withQAClient((client) => client.query(
      'SELECT amount::numeric::int AS shares FROM source_records WHERE transaction_id = $1 AND current ORDER BY 1', [bank]))
    expect(records.rows.map((row: { shares: number }) => row.shares)).toEqual([6, 9, 15])
    await page.goto(`/accounts/${accountID}/holdings`)
    await expect(page.getByText(/^35( units)?$/).filter({ visible: true }).first()).toBeVisible()
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})

test('releases that fit two bank entries wait until the owner chooses', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `equity-ask-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite })
  try {
    const cookie = await signin(user.email, user.password)
    await call(cookie, 'POST', '/assets/ensure', { symbol: 'ACME', kind: 'equity', display_name: 'ACME' })
    const account = await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    const accountID = account.data.id as number
    await withQAClient((client) => client.query(
      `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description)
       SELECT $1, $2, id, 'flow', 30, day, 'plaid', 'Distribution' FROM assets, (VALUES (DATE '2025-07-14'), ('2025-07-16')) days (day)
       WHERE symbol = 'ACME' AND kind = 'equity'`, [user.id, accountID]))
    await signIn(page, user.email, user.password)

    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles({
      name: 'synthetic-equity-summary.pdf', mimeType: 'application/pdf',
      buffer: syntheticEquityStatementPDF('ACME', '15', '35.000000', [15, 9, 6]),
    })
    await dialog.getByRole('button', { name: /Send & preview|Preview PDF/ }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    const ticker = dialog.getByRole('button', { name: 'Use this ticker' })
    if (await ticker.isVisible()) await ticker.click()
    const question = dialog.getByText('The bank may have recorded this already, so choose here.')
    await expect(question).toHaveCount(1)
    await question.scrollIntoViewIfNeeded()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-ask-preview.png') })
    // The file can be saved without an answer. Nothing is booked for the lines.
    await dialog.getByRole('button', { name: /^(Save statement|Import \d+ new)$/ }).click()
    await expect(page.getByRole('dialog')).toBeHidden()
    const onTheDay = async () => ((await call(cookie, 'GET', '/transactions?limit=50')).data as { transaction_date: string }[])
      .filter((entry) => entry.transaction_date.startsWith('2025-07-15'))
    expect(await onTheDay()).toHaveLength(0)

    await page.goto(`/accounts/${accountID}/reconciliation`)
    const waiting = page.getByText('3 to check', { exact: true })
    await expect(waiting).toBeVisible()
    await waiting.scrollIntoViewIfNeeded()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-ask-waiting.png') })
    await waiting.click()
    const choice = page.getByLabel(/^Match evidence/).first()
    await expect(choice.getByRole('option', { name: /30 shares on 2025-07-1[46]/ })).toHaveCount(2)
    await choice.selectOption({ index: 1 })
    await page.getByRole('button', { name: 'Confirm choice' }).first().click()
    // One choice settles all lines of the total.
    await expect(page.getByText(/to check$/)).toHaveCount(0)
    await expectNoOverflow(page)
    expect(await onTheDay()).toHaveLength(0)
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})
