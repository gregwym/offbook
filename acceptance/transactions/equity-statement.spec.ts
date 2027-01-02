import { expect, test, type Locator, type Page } from '@playwright/test'
import pg from 'pg'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { qaDatabaseURL } from '../fixtures/env.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, savePrice, signin, withQAClient } from '../fixtures/state.mjs'
import { equityStatementReading, scatteredStatement, syntheticEquityStatementPDF } from '../fixtures/equity-statement.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { closeTx, openTx, txRow } from '../fixtures/transactionRow.mjs'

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

type Reading = Parameters<typeof equityStatementReading>

const plan = (...reading: Reading) => ({
  name: 'synthetic-equity-summary.pdf', mimeType: 'application/pdf', buffer: syntheticEquityStatementPDF(...reading),
})

async function answers(config: unknown) {
  const res = await fetch(`${mockURL}/control/config`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(config),
  })
  if (!res.ok) throw new Error(`mock config: HTTP ${res.status}`)
}

// reads sets what the AI answers for the statement.
const reads = (...reading: Reading) => answers({ statement: equityStatementReading(...reading) })

async function connectAI(cookie: string) {
  const conn = await call(cookie, 'POST', '/ai/connections', {
    name: 'QA Synthetic Mock', protocol: 'openai', endpoint: 'http://ai-mock:8099/v1', api_key: 'qa-synthetic-key',
  })
  await call(cookie, 'PUT', '/ai/use-cases/statement_extraction', { connection_id: conn.data.id, model: 'gpt-6-luna', effort: 'high' })
}

const forgetAI = () => withQAClient(async (client) => {
  await client.query('DELETE FROM ai_use_cases')
  await client.query('DELETE FROM ai_connections')
})

// The AI settings are shared, so one journey uses them at a time.
async function asAdmin(suite: string, journey: (user: { id: number; email: string; password: string }, cookie: string) => Promise<void>) {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite })
  const lock = new pg.Client({ connectionString: qaDatabaseURL() })
  await lock.connect()
  await lock.query('SELECT pg_advisory_lock(960960)')
  try {
    await resetMock()
    await forgetAI()
    await withQAClient((client) => client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id]))
    await journey(user, await signin(user.email, user.password))
  } finally {
    await resetMock().catch(() => undefined)
    await forgetAI().catch(() => undefined)
    await lock.query('SELECT pg_advisory_unlock(960960)').catch(() => undefined)
    await lock.end().catch(() => undefined)
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
}

async function openImport(page: Page) {
  await page.goto('/accounts')
  await accountAction(page, 'Import transactions', accountName)
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  return dialog
}

test('an equity plan statement is read on the first click and its holdings show', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await asAdmin(`equity-${testInfo.project.name}`, async (user, cookie) => {
    await connectAI(cookie)
    await reads()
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
      await dialog.getByLabel('File', { exact: true }).setInputFiles(plan())
      await expect(dialog.getByText('Send to this destination')).toBeVisible()
      await dialog.getByRole('button', { name: 'Send & preview' }).click()
      await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
      await expect(dialog.getByText('Unvested 15').first()).toBeVisible()
      await expect(dialog.getByRole('button', { name: /^(Save statement|Import 7 new)$/ })).toBeEnabled()
      await expectNoOverflow(page)
      await expect(dialog.getByText('✓ The opening plus every change equals the closing: ACME 0 → 35, Cash $0.00 → $0.00.')).toBeVisible()
      await expect(dialog.getByText('Statement figures: opening $0.00 · closing $0.00')).toBeVisible()
      // The printed totals prove every row, so the covered source-check sentence
      // no longer shows in the single preview (#1249).
      await expect(dialog.getByRole('region', { name: 'Statement checks' })).toHaveCount(0)
      await dialog.getByRole('button', { name: 'Discard preview' }).click()
      await expect(dialog.getByText('Preview discarded. Nothing was posted to your ledger.')).toBeVisible()
      await dialog.getByRole('button', { name: 'Close', exact: true }).last().click()
      await expect(page.getByRole('dialog')).toBeHidden()
    }

    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles(plan())
    await dialog.getByRole('button', { name: 'Send & preview' }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    await dialog.getByRole('button', { name: /^(Save statement|Import 7 new)$/ }).click()
    await expect(page.getByRole('dialog')).toBeHidden()
    expect((await mockStats()).count, 'each click sends the statement once').toBe(3)

    const txns = await call(cookie, 'GET', '/transactions?limit=50')
    const descriptions = (txns.data as { description: string }[]).map((t) => t.description)
    expect(descriptions.some((d) => d.includes('Release (RB12345678)'))).toBe(true)
    expect(descriptions.some((d) => d.includes('Dividend (Cash)'))).toBe(true)
    expect(descriptions.some((d) => d.includes('ESPP Purchase'))).toBe(true)

    await page.goto(`/accounts/${accountID}`)
    // The row leads with a short name, and its details keep the printed text.
    const printed = 'Release (RB12345678)'
    await expect(txRow(page, printed).getByText('Release', { exact: true })).toBeVisible()
    await expect((await openTx(page, printed)).getByText(printed, { exact: true })).toBeVisible()
    await closeTx(page)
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
    await page.goto('/investments?period=all')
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
  })
})

test('without AI the import says so, and the same statement adds nothing twice', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await asAdmin(`equity-noai-${testInfo.project.name}`, async (user, cookie) => {
    await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    await signIn(page, user.email, user.password)

    const send = (dialog: Locator) => dialog.getByRole('button', { name: 'Send & preview' })
    const unconnected = await openImport(page)
    await unconnected.getByLabel('File', { exact: true }).setInputFiles(plan('Example Holdings'))
    await expect(unconnected.getByText('Connect one for Statement extraction in Settings first, or import a CSV file.')).toBeVisible()
    await expect(send(unconnected)).toBeDisabled()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-no-ai.png') })
    await connectAI(cookie)

    // A statement that does not add up says by how much.
    await reads('Example Holdings', '15', '36.000000')
    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles(plan('Example Holdings', '15', '36.000000'))
    await send(dialog).click()
    await expect(dialog.getByText(/Example Holdings goes from 0 to 36, a change of 36, but its rows add up to 35: a difference of 1\./)).toBeVisible({ timeout: 20_000 })
    await expect(dialog.getByText(/opening plus every change equals/)).toHaveCount(0)
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-difference.png') })
    await dialog.getByRole('button', { name: 'Discard preview' }).click()
    await expect(dialog.getByText('Preview discarded.')).toBeVisible()

    await reads('Example Holdings')
    await dialog.getByLabel('File', { exact: true }).setInputFiles(plan('Example Holdings'))
    await send(dialog).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    // The statement prints a company name, so the owner gives its ticker once.
    const symbol = dialog.getByLabel('Symbol for Example Holdings')
    await expect(symbol).toHaveValue('')
    await expect(dialog.getByRole('button', { name: /^(Save statement|Import 7 new)$/ })).toBeDisabled()
    const revised = page.waitForResponse((res) => /\/imports\/\d+\/commit$/.test(new URL(res.url()).pathname))
    await symbol.fill('ACME')
    await symbol.blur()
    expect((await revised).ok()).toBe(true)
    await expect(dialog.getByText('Example Holdings → ACME')).toBeVisible()
    await expectNoOverflow(page)
    await dialog.getByRole('button', { name: /^(Save statement|Import 7 new)$/ }).click()
    await expect(page.getByRole('dialog')).toBeHidden()
    expect((await call(cookie, 'GET', '/transactions?limit=50')).data as unknown[]).toHaveLength(7)

    const again = await openImport(page)
    await again.getByLabel('File', { exact: true }).setInputFiles(plan('Example Holdings'))
    await send(again).click()
    await expect(again.getByText(/You already imported this exact file/)).toBeVisible()
    await again.locator('summary', { hasText: 'Read it again' }).click()
    await again.getByRole('button', { name: 'Read again' }).click()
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
    expect((await call(cookie, 'GET', '/transactions?limit=50')).data as unknown[]).toHaveLength(7)
  })
})

test('releases that add up to one bank entry count once', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await asAdmin(`equity-total-${testInfo.project.name}`, async (user, cookie) => {
    await connectAI(cookie)
    await reads('ACME', '15', '35.000000', [15, 9, 6])
    await call(cookie, 'POST', '/assets/ensure', { symbol: 'ACME', kind: 'equity', display_name: 'ACME' })
    const account = await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    const accountID = account.data.id as number
    // The bank reported all shares of the day at once.
    const bank = await withQAClient(async (client) => {
      const { rows } = await client.query(
        `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description, description_clean)
         SELECT $1, $2, id, 'flow', 30, '2025-07-15', 'plaid', 'Distribution', 'Distribution' FROM assets WHERE symbol = 'ACME' AND kind = 'equity' RETURNING id`,
        [user.id, accountID])
      return Number(rows[0].id)
    })
    await signIn(page, user.email, user.password)

    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles(plan('ACME', '15', '35.000000', [15, 9, 6]))
    await dialog.getByRole('button', { name: 'Send & preview' }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    // Offbook settled it, so it is folded.
    await dialog.getByText('3 lines are in your ledger already', { exact: true }).click()
    const total = dialog.getByText(/^These lines add up to 30 ACME, which the bank already recorded on Jul 15, 2025\. The shares count once\.$/)
    await expect(total).toBeVisible()
    await expect(dialog.getByText('6 new', { exact: true })).toBeVisible()
    await total.scrollIntoViewIfNeeded()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-total.png') })
    await dialog.getByRole('button', { name: /^(Save statement|Import 6 new)$/ }).click()
    await expect(page.getByRole('dialog')).toBeHidden()

    const entries = (await call(cookie, 'GET', '/transactions?limit=50')).data as { id: number; transaction_date: string; symbol?: string }[]
    expect(entries.filter((entry) => entry.transaction_date.startsWith('2025-07-15')).map((entry) => entry.id)).toEqual([bank])
    // Each line keeps its original behind the bank's entry.
    const records = await withQAClient((client) => client.query(
      'SELECT amount::numeric::int AS shares FROM source_records WHERE transaction_id = $1 AND current ORDER BY 1', [bank]))
    expect(records.rows.map((row: { shares: number }) => row.shares)).toEqual([6, 9, 15])
    await page.goto(`/accounts/${accountID}/holdings`)
    await expect(page.getByText(/^35( units)?$/).filter({ visible: true }).first()).toBeVisible()
  })
})

test('releases that fit two bank entries wait until the owner chooses', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await asAdmin(`equity-ask-${testInfo.project.name}`, async (user, cookie) => {
    await connectAI(cookie)
    await reads('ACME', '15', '35.000000', [15, 9, 6])
    await call(cookie, 'POST', '/assets/ensure', { symbol: 'ACME', kind: 'equity', display_name: 'ACME' })
    const account = await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    const accountID = account.data.id as number
    await withQAClient((client) => client.query(
      `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description, description_clean)
       SELECT $1, $2, id, 'flow', 30, day, 'plaid', 'Distribution', 'Distribution' FROM assets, (VALUES (DATE '2025-07-14'), ('2025-07-16')) days (day)
       WHERE symbol = 'ACME' AND kind = 'equity'`, [user.id, accountID]))
    await signIn(page, user.email, user.password)

    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles(plan('ACME', '15', '35.000000', [15, 9, 6]))
    await dialog.getByRole('button', { name: 'Send & preview' }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    const question = dialog.getByRole('region', { name: 'Already in your ledger?' }).getByRole('combobox')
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
  })
})

test('an event that a long statement prints twice counts once, without a question', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await asAdmin(`equity-repeats-${testInfo.project.name}`, async (user, cookie) => {
    await connectAI(cookie)
    const statement = scatteredStatement()
    await answers({ statement: statement.reading, repeats: statement.repeats })
    await call(cookie, 'POST', '/assets/ensure', { symbol: 'EXRB', kind: 'equity', display_name: 'Example Robotics Inc - Ordinary Shares - Class A' })
    const account = await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    const accountID = account.data.id as number
    // The bank reported the second release as the shares that were left after tax.
    await withQAClient((client) => client.query(
      `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description, description_clean)
       SELECT $1, $2, id, 'flow', shares, day, 'plaid', 'Distribution', 'Distribution' FROM assets, (VALUES (100, DATE '2025-12-01'), (19, '2026-06-10')) held (shares, day)
       WHERE symbol = 'EXRB' AND kind = 'equity'`, [user.id, accountID]))
    await withQAClient((client) => client.query(
      `INSERT INTO positions (user_id, account_id, asset_id, quantity)
       SELECT $1, $2, id, 119 FROM assets WHERE symbol = 'EXRB' AND kind = 'equity'`, [user.id, accountID]))
    await signIn(page, user.email, user.password)

    const dialog = await openImport(page)
    await dialog.getByLabel('File', { exact: true }).setInputFiles({ name: 'scattered.pdf', mimeType: 'application/pdf', buffer: statement.pdf })
    await dialog.getByRole('button', { name: 'Send & preview' }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    expect((await mockStats()).count, 'two parts and the comparison').toBe(3)
    await expect(dialog.getByText('✓ The opening plus every change equals the closing: Example Robotics 100 → 119, Cash $0.00 → $0.00.')).toBeVisible()
    await expect(dialog.getByText('Example Robotics → EXRB')).toBeVisible()
    const repeats = dialog.getByText('3 rows repeat an event of another line and are left out: Released EX-4101 on 2026-03-10, 40 Example Robotics, page 4 (line 1); '
      + 'Withheld for tax EX-4101 on 2026-03-10, -15 Example Robotics, page 4 (line 2); Sold EX-4101 on 2026-03-10, -25 Example Robotics, page 4 (line 3).')
    await expect(repeats).toBeVisible()
    await expect(dialog.getByText(/Line 5: the statement prints units that were sold and no money for them, so only the units are booked\./)).toBeVisible()
    await expect(dialog.getByText('4 new', { exact: true })).toBeVisible()
    await repeats.evaluate((element) => element.scrollIntoView({ block: 'center' }))
    await expect(repeats).toBeInViewport({ ratio: 1 })
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-repeats.png') })
    await dialog.getByRole('button', { name: /^(Save statement|Import 4 new)$/ }).click()
    await expect(page.getByRole('dialog')).toBeHidden()
    await page.goto(`/accounts/${accountID}/holdings`)
    await expect(page.getByText(/^119( units)?$/).filter({ visible: true }).first()).toBeVisible()
  })
})
