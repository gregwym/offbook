import { expect, test } from '@playwright/test'
import pg from 'pg'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { qaDatabaseURL } from '../fixtures/env.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, get, post, signin, withQAClient } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { closeTx, openTx, txAction, txRow } from '../fixtures/transactionRow.mjs'

// #1117: imported CSV transactions lead with a readable name from the
// isolated synthetic model, keep the raw bank description in the drawer, let
// a user rename win and stay searchable by both the new name and the original
// entry. Reports call a payee by the same name (#1333). Runs on desktop and
// mobile against the real stack with the synthetic AI receiver; no real
// provider or production data is used.

const mockURL = process.env.QA_AI_MOCK_URL ?? 'http://localhost:18001'

async function resetMock() {
  let res = await fetch(`${mockURL}/control/reset`, { method: 'POST' })
  if (!res.ok) throw new Error(`mock reset: HTTP ${res.status}`)
  res = await fetch(`${mockURL}/control/config`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ delay_ms: 0 }),
  })
  if (!res.ok) throw new Error(`mock config: HTTP ${res.status}`)
}

const transferRaw = 'ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING'
const payrollRaw = 'DEPOSIT FROM NORTHWIND PAYROLL TRACE 789654'
const interestRaw = 'INTEREST PAID FROM 01/01/2026 TO 01/31/2026'
// The bank writes another code for every payment of the same rent.
const rentRaw = 'PAYMENT TO FABRIKAM CARD-HOUSING Q1W2E3R4T5'
const rentAgainRaw = 'PAYMENT TO FABRIKAM CARD-HOUSING Z9Y8X7W6V5'
const cardRaw = 'PAYMENT TO FABRIKAM CARD-PMT K1L2M3N4P5'
// Within the current month and not after today, so Insights shows it at once.
const now = new Date()
const day = (n: number) =>
  `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-${String(Math.min(n, now.getUTCDate())).padStart(2, '0')}`
const csv = [
  'Date,Description,Amount',
  `${day(1)},${transferRaw},-25.00`,
  `${day(2)},${payrollRaw},2100.00`,
  `${day(3)},${interestRaw},1.25`,
  `${day(4)},${rentRaw},-900.00`,
  `${day(5)},${rentAgainRaw},-901.00`,
  `${day(6)},${cardRaw},-55.00`,
].join('\n')

test.describe('CSV readable display names', () => {
  test('list, raw description, user rename priority and both searches need no extra step', async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const suite = `csv-display-${testInfo.project.name}`
    await deleteThrowawayUsers(suite)
    const user = await createThrowawayUser({ suite, admin: true })
    await withQAClient((client) => client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id]))

    // AI settings are instance-wide, so serialize the two viewport projects.
    const lock = new pg.Client({ connectionString: qaDatabaseURL() })
    await lock.connect()
    await lock.query('SELECT pg_advisory_lock(960960)')
    try {
      await resetMock()
      await withQAClient(async (client) => {
        await client.query('DELETE FROM ai_use_cases')
        await client.query('DELETE FROM ai_connections')
      })
      const cookie = await signin(user.email, user.password)
      const connection = await call(cookie, 'POST', '/ai/connections', {
        name: 'QA Synthetic Mock', protocol: 'openai', endpoint: 'http://ai-mock:8099/v1', api_key: 'qa-synthetic-key',
      })
      await call(cookie, 'PUT', '/ai/use-cases/categorization', {
        connection_id: connection.data.id, model: 'gpt-6-luna',
      })
      // Keep automatic categorization out of other tests' rows while the
      // synthetic model is enabled for this journey; CSV display names do not
      // depend on active_since.
      await withQAClient((client) => client.query(
        "UPDATE ai_use_cases SET active_since = now() + interval '1 day' WHERE key = 'categorization'",
      ))
      const accountName = 'CSV Display Checking'
      await post(cookie, '/accounts', {
        name: accountName, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
      })

      // Normal import from Accounts: no extra confirmation or naming step.
      await signIn(page, user.email, user.password)
      await page.goto('/accounts')
      await accountAction(page, 'Import transactions', accountName)
      const dialog = page.getByRole('dialog')
      await expect(dialog).toBeVisible()
      await dialog.locator('select').first().selectOption({ label: accountName })
      await dialog.locator('input[type=file]').setInputFiles({
        name: 'bank-export.csv', mimeType: 'text/csv', buffer: Buffer.from(csv),
      })
      await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
      await dialog.getByRole('button', { name: 'Import 6 new' }).click()
      await expect(page.getByRole('dialog')).toHaveCount(0)

      // The list is readable at once, without any extra step: it shows the local
      // short name, or the model name when the background pass was faster.
      await page.goto('/transactions')
      for (const [raw, name] of [
        [transferRaw, /^(Transfer To Savings|Savings transfer)$/],
        [payrollRaw, /^(Deposit From Northwind Payroll|Payroll from Northwind)$/],
        [interestRaw, /^Interest [Pp]aid$/],
      ] as const) {
        await expect(txRow(page, raw).getByText(name)).toBeVisible({ timeout: 10_000 })
        await expect(txRow(page, raw).getByText(raw, { exact: true })).toHaveCount(0)
      }
      await expect.poll(async () => {
        const listed = await get(cookie, '/transactions?limit=50')
        const rows = listed.data as { description?: string, csv_display_name?: string }[]
        const names = new Map(rows.map((row) => [row.description, row.csv_display_name]))
        return [transferRaw, payrollRaw, interestRaw, rentRaw, rentAgainRaw, cardRaw].map((raw) => names.get(raw))
      }, { timeout: 25_000, message: 'background pass fills the model names' }).toEqual([
        'Savings transfer', 'Payroll from Northwind', 'Interest paid',
        'Fabrikam rent payment', 'Fabrikam rent payment', 'Fabrikam card payment',
      ])
      await page.reload()
      for (const [raw, name] of [[transferRaw, 'Savings transfer'], [payrollRaw, 'Payroll from Northwind'], [interestRaw, 'Interest paid']]) {
        await expect(txRow(page, raw).getByText(name, { exact: true })).toBeVisible()
        await expect(txRow(page, raw).getByText(raw, { exact: true })).toHaveCount(0)
      }
      await expectNoOverflow(page)
      await testInfo.attach(`${testInfo.project.name}-csv-names-list`, {
        body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
      })

      // Opening a row keeps the original bank description in its details.
      let drawer = await openTx(page, transferRaw)
      await expect(drawer.getByRole('heading', { name: 'Savings transfer' })).toBeVisible()
      await expect(drawer.getByText('Bank description')).toBeVisible()
      await expect(drawer.getByText(transferRaw, { exact: true })).toBeVisible()
      await expectNoOverflow(page)
      await closeTx(page)

      // A user rename wins; clearing it brings the readable CSV name back.
      await txAction(page, transferRaw, `Edit details for ${transferRaw}`)
      const edit = page.getByRole('dialog', { name: 'Edit details' })
      await expect(edit).toBeVisible()
      await edit.getByLabel('Merchant').fill('Rainy day fund')
      await edit.getByRole('button', { name: 'Save' }).click()
      await expect(edit).toBeHidden()
      drawer = page.getByRole('dialog', { name: `Transaction ${transferRaw}` })
      await expect(drawer.getByRole('heading', { name: 'Rainy day fund' })).toBeVisible()
      await closeTx(page)
      await expect(txRow(page, transferRaw).getByText('Rainy day fund', { exact: true })).toBeVisible()
      await expect(txRow(page, transferRaw).getByText('Savings transfer', { exact: true })).toHaveCount(0)
      await txAction(page, transferRaw, `Edit details for ${transferRaw}`)
      await expect(edit).toBeVisible()
      await edit.getByLabel('Merchant').fill('')
      await edit.getByRole('button', { name: 'Save' }).click()
      await expect(edit).toBeHidden()
      await expect(page.getByRole('dialog', { name: `Transaction ${transferRaw}` }).getByRole('heading', { name: 'Savings transfer' })).toBeVisible()
      await closeTx(page)

      // Search works with the readable name and with the original bank text.
      const search = page.getByPlaceholder('description or merchant')
      await search.fill('Payroll from Northwind')
      await expect(txRow(page, payrollRaw).getByText('Payroll from Northwind', { exact: true })).toBeVisible()
      await expect(txRow(page, transferRaw)).toHaveCount(0)
      await search.fill('789654')
      await expect(txRow(page, payrollRaw).getByText('Payroll from Northwind', { exact: true })).toBeVisible()
      await expect(txRow(page, interestRaw)).toHaveCount(0)
      await search.fill('')
      await expect(txRow(page, interestRaw).getByText('Interest paid', { exact: true })).toBeVisible()
      await expectNoOverflow(page)
      await testInfo.attach(`${testInfo.project.name}-csv-names-search`, {
        body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
      })

      // Insights adds up both rents under the name the list shows.
      await page.goto('/insights')
      await page.getByRole('button', { name: 'Merchants', exact: true }).click()
      const rent = page.getByRole('list', { name: 'Top merchants' }).getByRole('listitem').filter({ hasText: 'Fabrikam rent payment' })
      await expect(rent).toHaveCount(1)
      await expect(rent).toContainText('×2')
      await expect(rent).toContainText('1,801.00')
      await expectNoOverflow(page)
      await rent.scrollIntoViewIfNeeded()
      await testInfo.attach(`${testInfo.project.name}-csv-names-insights`, {
        body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
      })
      await page.goto('/transactions')

      // Organize asks once per payee and purpose under the same name and still
      // shows the bank's text of each row.
      await page.getByRole('button', { name: /^Organize transactions/ }).click()
      const organize = page.getByRole('dialog', { name: 'Organize transactions' })
      await expect(organize.getByRole('button', { name: /^Show transactions for/ })).toHaveCount(5)
      await expect(organize.getByRole('button', { name: 'Show transactions for Fabrikam card payment' })).toBeVisible()
      await organize.getByRole('button', { name: 'Show transactions for Fabrikam rent payment' }).click()
      for (const raw of [rentRaw, rentAgainRaw]) await expect(organize.getByText(raw)).toBeVisible()
      // A group of one needs no opening.
      await expect(organize.getByText(cardRaw)).toBeVisible()
      await expectNoOverflow(page)
      await testInfo.attach(`${testInfo.project.name}-csv-names-organize`, {
        body: await page.screenshot(), contentType: 'image/png',
      })
      // The file's own line opens on top and closes back to the same place.
      await organize.getByRole('button', { name: /^Original records for Fabrikam rent payment/ }).first().click()
      const records = page.getByRole('dialog', { name: 'Original records' })
      await expect(records.getByText('bank-export.csv').first()).toBeVisible()
      await records.getByRole('button', { name: 'Close' }).click()
      await expect(records).toHaveCount(0)
      for (const raw of [rentRaw, rentAgainRaw]) await expect(organize.getByText(raw)).toBeVisible()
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
})
