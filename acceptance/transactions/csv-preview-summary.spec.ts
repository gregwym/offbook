import { expect, test, type Page } from '@playwright/test'
import pg from 'pg'
import { signIn } from '../fixtures/session.mjs'
import { expectInViewport, expectNoOverflow } from '../fixtures/layout.mjs'
import { acceptanceAPIURL, qaDatabaseURL } from '../fixtures/env.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, signin, withQAClient } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'

// Batch 4 for #1175: a chosen CSV keeps one short notice with folded details
// and no PDF/photo wording, and the preview's Money in/out totals add up the
// signed cash each row shows. Runs in the whole modal on desktop and a narrow
// mobile viewport.

const mockURL = process.env.QA_AI_MOCK_URL ?? 'http://localhost:18001'

async function resetMock() {
  let res = await fetch(`${mockURL}/control/reset`, { method: 'POST' })
  if (!res.ok) throw new Error(`mock reset: HTTP ${res.status}`)
  res = await fetch(`${mockURL}/control/config`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ delay_ms: 0 }),
  })
  if (!res.ok) throw new Error(`mock config: HTTP ${res.status}`)
}

async function mockCount(): Promise<number> {
  const res = await fetch(`${mockURL}/control/stats`)
  if (!res.ok) throw new Error(`mock stats: HTTP ${res.status}`)
  return ((await res.json()) as { count: number }).count
}

async function lockAI() {
  const lock = new pg.Client({ connectionString: qaDatabaseURL() })
  await lock.connect()
  await lock.query('SELECT pg_advisory_lock(960960)')
  return lock
}

async function releaseAI(lock: pg.Client, suite: string) {
  await withQAClient(async (client) => {
    await client.query('DELETE FROM ai_use_cases')
    await client.query('DELETE FROM ai_connections')
  }).catch(() => undefined)
  await resetMock().catch(() => undefined)
  await deleteThrowawayUsers(suite).catch(() => undefined)
  // Release the shared mock last so the next spec starts with a clean count.
  await lock.query('SELECT pg_advisory_unlock(960960)').catch(() => undefined)
  await lock.end().catch(() => undefined)
}

async function openImport(page: Page, account: string) {
  await page.goto('/accounts')
  await accountAction(page, 'Import transactions', account)
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  await dialog.locator('select').first().selectOption({ label: account })
  return dialog
}

async function chooseFile(page: Page, name: string, mimeType: string, body: string) {
  await page.locator('input[type=file]').setInputFiles({ name, mimeType, buffer: Buffer.from(body) })
}

async function prepareAdminWithAI(suite: string) {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  await withQAClient((client) => client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id]))
  const lock = await lockAI()
  await resetMock()
  await withQAClient(async (client) => {
    await client.query('DELETE FROM ai_use_cases')
    await client.query('DELETE FROM ai_connections')
  })
  const cookie = await signin(user.email, user.password)
  const connection = await call(cookie, 'POST', '/ai/connections', {
    name: 'QA Synthetic Mock', protocol: 'openai', endpoint: 'http://ai-mock:8099/v1', api_key: 'qa-synthetic-key',
  })
  await call(cookie, 'PUT', '/ai/use-cases/statement_extraction', {
    connection_id: connection.data.id, model: 'gpt-6-luna',
  })
  return { user, cookie, lock }
}

test.describe('CSV preview notice and cash totals', () => {
  test('keeps one CSV sentence with folded details and restores the PDF notice for a PDF', async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    const suite = `csv-notice-${testInfo.project.name}`
    const { user, cookie, lock } = await prepareAdminWithAI(suite)
    try {
      const accountName = `CSV Notice ${testInfo.project.name}`
      await call(cookie, 'POST', '/accounts', {
        name: accountName, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
      })
      await signIn(page, user.email, user.password)
      const dialog = await openImport(page, accountName)
      const csv = 'Date,Description,Amount\n2026-12-01,Example Shop,-4.50\n'
      const sentence = 'If needed, Preview sends the headers and the redacted transaction details of every line to QA Synthetic Mock to identify columns, activities, asset types and renamed securities.'

      // Before a file is chosen, the generic File hint still names every kind.
      await expect(dialog.getByText(/A CSV can list transactions or holdings/)).toBeVisible()

      await chooseFile(page, 'synthetic-notice.csv', 'text/csv', csv)
      const disclosure = dialog.getByRole('region', { name: /column help/i })
      await expect(disclosure).toBeVisible()
      await expect(disclosure).toContainText(sentence)
      const details = disclosure.locator('details')
      await expect(details).not.toHaveAttribute('open', '')
      // Collapsed: only the sentence and the disclosure summary are visible text.
      const collapsed = await disclosure.innerText()
      expect(collapsed).toContain(sentence)
      expect(collapsed).toContain('Model, host and privacy notes')
      expect(collapsed).not.toContain('gpt-6-luna')
      expect(collapsed).not.toContain('identifying values')
      expect(collapsed).not.toContain('Clicking Preview is your consent')
      // No PDF/photo wording anywhere while a CSV is selected.
      expect(await dialog.innerText()).not.toMatch(/PDF|photo/i)
      await expect(dialog.getByRole('button', { name: 'Map columns locally' })).toBeVisible()
      await expect(dialog.getByRole('button', { name: 'Preview', exact: true })).toBeVisible()
      await expectInViewport(page, disclosure)
      await expectNoOverflow(page)

      // Reading order: File, then the one CSV sentence with details, then the buttons.
      const fileBox = (await dialog.locator('input[type=file]').boundingBox())!
      const noticeBox = (await disclosure.boundingBox())!
      const localBox = (await dialog.getByRole('button', { name: 'Map columns locally' }).boundingBox())!
      const previewBox = (await dialog.getByRole('button', { name: 'Preview', exact: true }).boundingBox())!
      expect(fileBox.y).toBeLessThan(noticeBox.y)
      expect(noticeBox.y).toBeLessThan(localBox.y)
      expect(localBox.y < previewBox.y || (Math.abs(localBox.y - previewBox.y) < 2 && localBox.x < previewBox.x)).toBe(true)

      // Expanding details reveals the model, host and privacy notes.
      await details.locator('summary').click()
      await expect(details).toHaveAttribute('open', '')
      await expect(disclosure).toContainText('Model: gpt-6-luna · Host: ai-mock:8099')
      await expect(disclosure).toContainText('Account numbers, card numbers, contact details and other identifying values are removed before sending.')
      await expect(disclosure).toContainText('Clicking Preview is your consent for this file; nothing is posted to your ledger. Use Map columns locally to keep the file from going to AI.')
      await expectInViewport(page, dialog.getByRole('button', { name: 'Preview', exact: true }))
      await expectNoOverflow(page)
      await testInfo.attach(`${testInfo.project.name}-csv-notice`, {
        body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
      })

      // Switching back to a PDF restores its own destination notice and File hint.
      await chooseFile(page, 'synthetic-notice.pdf', 'application/pdf', '%PDF-1.4 synthetic')
      await expect(dialog.getByRole('region', { name: /column help/i })).toHaveCount(0)
      await expect(dialog.getByRole('region', { name: 'Destination and document scope' })).toContainText(/will be sent to ai-mock:8099/i)
      await expect(dialog.getByText('PDF and photos leave this app only after your explicit click below.')).toBeVisible()
      await expect(dialog.getByRole('button', { name: 'Map columns locally' })).toHaveCount(0)
      await expectNoOverflow(page)

      // A newly chosen CSV shows the single sentence again, folded and without PDF wording.
      await chooseFile(page, 'synthetic-notice-again.csv', 'text/csv', csv)
      const again = dialog.getByRole('region', { name: /column help/i })
      await expect(again).toContainText(sentence)
      await expect(again.locator('details')).not.toHaveAttribute('open', '')
      expect(await again.innerText()).not.toContain('gpt-6-luna')
      expect(await dialog.innerText()).not.toMatch(/PDF|photo/i)
      await expect(dialog.getByRole('button', { name: 'Map columns locally' })).toBeVisible()
      expect(await mockCount()).toBe(0)
      await expectNoOverflow(page)
    } finally {
      await releaseAI(lock, suite)
    }
  })

  test('local ABC mapping shows two sample rows, 43 in and 81 out, and keeps them once through asset type selection', async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    const suite = `csv-cash-${testInfo.project.name}`
    const { user, cookie, lock } = await prepareAdminWithAI(suite)
    try {
      const symbol = `QA${Date.now().toString(36).toUpperCase()}${testInfo.project.name.startsWith('mobile') ? 'M' : 'D'}`
      const accountName = `CSV Cash ${testInfo.project.name}`
      const account = await call(cookie, 'POST', '/accounts', {
        name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
      })
      const csv = [
        'Activity for period',
        '',
        'Trade Dt,Action,Symbol,Quantity,Price,Security Description,Net Cash',
        `12/15/2026,Buy,${symbol},2,40,"Buy Example, Inc.",-81.00`,
        `12/17/2026,Sell,${symbol},-1,44,Sell Example,43.00`,
      ].join('\n')
      await signIn(page, user.email, user.password)
      const dialog = await openImport(page, accountName)
      await chooseFile(page, 'synthetic-local-abc.csv', 'text/csv', csv)

      // Local-only path: no outbound request, compact notice kept before mapping.
      const disclosure = dialog.getByRole('region', { name: /column help/i })
      await expect(disclosure).toContainText('If needed, Preview sends the headers and the redacted transaction details of every line to QA Synthetic Mock to identify columns, activities, asset types and renamed securities.')
      await expect(disclosure.locator('details')).not.toHaveAttribute('open', '')
      await dialog.getByRole('button', { name: 'Map columns locally' }).click()
      await expect(dialog.getByText('Map your columns')).toBeVisible()
      await expect(dialog.getByRole('region', { name: 'First rows from your file' })).toBeVisible()
      expect(await dialog.innerText()).not.toMatch(/PDF|photo/i)
      expect(await mockCount()).toBe(0)
      await expectNoOverflow(page)

      await dialog.getByRole('combobox', { name: 'Date', exact: true }).selectOption('Trade Dt')
      await dialog.getByRole('combobox', { name: 'How dates are written (optional)' }).selectOption('MM/DD/YYYY')
      await dialog.getByRole('combobox', { name: 'Amount', exact: true }).selectOption('Net Cash')
      await dialog.getByRole('combobox', { name: 'Description', exact: true }).selectOption('Security Description')
      await dialog.getByRole('combobox', { name: 'Activity (optional)' }).selectOption('Action')
      await dialog.getByRole('combobox', { name: 'Symbol (optional)' }).selectOption('Symbol')
      await dialog.getByRole('combobox', { name: 'Quantity (optional)' }).selectOption('Quantity')
      await dialog.getByRole('button', { name: 'Preview', exact: true }).click()

      await expect(dialog.getByText('2 new', { exact: true })).toBeVisible({ timeout: 20_000 })
      const chooser = dialog.getByRole('region', { name: 'Asset type for new symbols' })
      await expect(chooser).toBeVisible()
      await expect(chooser).toContainText(symbol)
      expect(await mockCount()).toBe(0)

      // Every trade row stays visible with printed units and signed cash, while
      // Money in/out add the cash once (43 in, 81 out), never the units.
      await expect(dialog.getByText('Money in $43.00 (1) · Money out $81.00 (1)')).toBeVisible()
      const previewRows = dialog.locator('table').filter({ has: page.getByRole('columnheader', { name: 'Status' }) }).locator('tbody tr')
      const buyRow = previewRows.filter({ hasText: 'Buy Example, Inc.' })
      await expect(buyRow).toContainText(`2 ${symbol}`)
      await expect(buyRow).toContainText('-81 USD')
      const sellRow = previewRows.filter({ hasText: 'Sell Example' })
      await expect(sellRow).toContainText(`-1 ${symbol}`)
      await expect(sellRow).toContainText('43 USD')
      await expectInViewport(page, dialog.getByText('Money in $43.00 (1) · Money out $81.00 (1)'))
      await expectNoOverflow(page)
      await testInfo.attach(`${testInfo.project.name}-abc-preview`, {
        body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
      })

      // Choosing the asset type re-previews from the same rows without AI and
      // does not count the cash a second time.
      const select = chooser.getByLabel(`Asset type for ${symbol}`)
      await expectInViewport(page, select)
      await expect(select).toHaveValue('')
      await select.selectOption('equity')
      await expect(select).toHaveValue('equity')
      await expect(chooser).toContainText('These rows will be saved under the chosen asset type.')
      await expect(dialog.getByText('Money in $43.00 (1) · Money out $81.00 (1)')).toBeVisible()
      await expect(dialog.getByRole('button', { name: 'Import 2 new' })).toBeEnabled()
      await expect(dialog.getByText('2 new', { exact: true })).toBeVisible()
      expect(await mockCount()).toBe(0)
      await expectNoOverflow(page)
      await testInfo.attach(`${testInfo.project.name}-abc-asset-type`, {
        body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
      })

      // Nothing was committed; choosing another file drops the old preview and totals.
      await chooseFile(page, 'synthetic-other.csv', 'text/csv', 'Date,Description,Amount\n2026-12-02,Example Shop,-4.50\n')
      await expect(dialog.getByText(/Money in/)).toHaveCount(0)
      await expect(dialog.getByText('2 new', { exact: true })).toHaveCount(0)
      await expect(dialog.getByRole('region', { name: /column help/i })).toBeVisible()
      const entries = (await (await fetch(`${acceptanceAPIURL()}/transactions?account_id=${account.data.id}&limit=10`, { headers: { cookie } })).json()).data
      expect(entries).toHaveLength(0)
    } finally {
      await releaseAI(lock, suite)
    }
  })
})
