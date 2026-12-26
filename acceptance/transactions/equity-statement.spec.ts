import { expect, test, type Page } from '@playwright/test'
import pg from 'pg'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { qaDatabaseURL } from '../fixtures/env.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, signin, withQAClient } from '../fixtures/state.mjs'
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
      await expect(dialog.getByText('ACME').first()).toBeVisible()
      await expect(dialog.getByRole('button', { name: /^(Save statement|Import 5 new)$/ })).toBeEnabled()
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
    await expect(page.getByText(/35/).filter({ visible: true }).first()).toBeVisible()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('equity-holdings.png'), fullPage: false })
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
