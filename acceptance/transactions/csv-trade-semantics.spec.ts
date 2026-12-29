import { expect, test, type Page } from '@playwright/test'
import pg from 'pg'
import { signIn } from '../fixtures/session.mjs'
import { expectInViewport, expectNoOverflow } from '../fixtures/layout.mjs'
import { qaDatabaseURL } from '../fixtures/env.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, get, signin, withQAClient } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'

const mockURL = process.env.QA_AI_MOCK_URL ?? 'http://localhost:18001'

async function resetMock() {
  let res = await fetch(`${mockURL}/control/reset`, { method: 'POST' })
  if (!res.ok) throw new Error(`mock reset: HTTP ${res.status}`)
  res = await fetch(`${mockURL}/control/config`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ delay_ms: 0 }),
  })
  if (!res.ok) throw new Error(`mock config: HTTP ${res.status}`)
}

async function configureMock(body: Record<string, unknown>) {
  const res = await fetch(`${mockURL}/control/config`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`mock config: HTTP ${res.status}`)
}

async function mockStats(): Promise<{ count: number; requests: Array<{ kind: string }> }> {
  const res = await fetch(`${mockURL}/control/stats`)
  if (!res.ok) throw new Error(`mock stats: HTTP ${res.status}`)
  return res.json() as Promise<{ count: number; requests: Array<{ kind: string }> }>
}

async function openImport(page: Page, account: string) {
  await page.goto('/accounts')
  await accountAction(page, 'Import transactions', account)
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  await dialog.locator('select').first().selectOption({ label: account })
  return dialog
}

async function chooseStatement(page: Page, name: string, body: string) {
  await page.locator('input[type=file]').setInputFiles({ name, mimeType: 'text/csv', buffer: Buffer.from(body) })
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
  await lock.query('SELECT pg_advisory_unlock(960960)').catch(() => undefined)
  await lock.end().catch(() => undefined)
  await deleteThrowawayUsers(suite).catch(() => undefined)
}

test.describe('CSV trade semantics and inline activity choice', () => {
  test('one Preview identifies columns and trades despite a title, a dash row and a closing note, and saves three entries with one consent', async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const suite = `csv-semantics-${testInfo.project.name}`
    await deleteThrowawayUsers(suite)
    const user = await createThrowawayUser({ suite, admin: true })
    await withQAClient((client) => client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id]))
    const lock = await lockAI()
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
      await call(cookie, 'PUT', '/ai/use-cases/statement_extraction', {
        connection_id: connection.data.id, model: 'gpt-6-luna',
      })
      const symbol = `QS${Date.now().toString(36).toUpperCase()}${testInfo.project.name.startsWith('mobile') ? 'M' : 'D'}`
      await call(cookie, 'POST', '/assets/ensure', { symbol, kind: 'equity', display_name: symbol })
      const accountName = `CSV Semantics ${testInfo.project.name}`
      const account = await call(cookie, 'POST', '/accounts', {
        name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
      })
      const accountID = account.data.id
      const csv = [
        'Activity for Example Account',
        '',
        'Activity/Trade Date,Transaction Date,Settlement Date,Activity Type,Description,Symbol,Cusip,Quantity #,Price $,Amount $,Commission,Category,Note',
        `11/23/2026,11/23/2026,11/24/2026,Dividend,Example Growth ETF DIVIDEND REINVESTMENT,${symbol},--,0.375,80.01,-30.00,0.0,--,--`,
        `11/23/2026,11/23/2026,11/23/2026,Dividend,Example Growth ETF,${symbol},--,,,30.08,0.0,--,--`,
        '11/24/2026,11/24/2026,--,--,Example fund renamed,--,--,--,--,--,--,--,--',
        '',
        '"Prices may be delayed, see the terms."',
      ].join('\n')
      await configureMock({
        csv_mapping: {
          date: 'Transaction Date', date_format: 'MM/DD/YYYY', description: 'Description',
          amount: 'Amount $', debit: '', credit: '', activity: 'Activity Type', symbol: 'Symbol',
          quantity: 'Quantity #', balance: '', flip_sign: false,
        },
        csv_activities: [{ line: 4, activity: 'buy' }, { line: 5, activity: 'dividend' }],
      })

      await signIn(page, user.email, user.password)
      const dialog = await openImport(page, accountName)
      await chooseStatement(page, 'synthetic-semantics.csv', csv)
      const disclosure = dialog.getByRole('region', { name: /column help/i })
      await expect(disclosure).toContainText('If needed, Preview sends headers and redacted transaction details to QA Synthetic Mock to identify columns and activities.')
      await expect(disclosure.locator('details')).not.toHaveAttribute('open', '')
      await expect(disclosure).not.toContainText(/first 2 data rows/i)
      await expect(dialog.getByRole('button', { name: 'Map columns locally' })).toBeVisible()
      await expectNoOverflow(page)
      expect((await mockStats()).count).toBe(0)

      await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
      await expect(dialog.getByText('2 new', { exact: true })).toBeVisible({ timeout: 20_000 })
      await expect(dialog.getByText('1 skipped', { exact: true })).toBeVisible()
      await expect(dialog.getByText('1 line is a note, not a transaction')).toBeVisible()
      const buyRow = dialog.locator('tbody tr').filter({ hasText: 'DIVIDEND REINVESTMENT' })
      await expect(buyRow).toContainText(`0.375 ${symbol}`)
      await expect(buyRow).toContainText('-30 USD')
      await expect(buyRow).toContainText('Buy · read by AI · Change')
      // The name does not say dividend. The file's own type does.
      const dividendRow = dialog.locator('tbody tr').filter({ hasText: `Example Growth ETF (${symbol})` })
      await expect(dividendRow).toContainText('$30.08')
      await expect(dividendRow).toContainText('Dividend · Change')
      await expect(dividendRow).not.toContainText('AI')
      await expect(dialog.getByText('Money in $30.08 (1) · Money out $30.00 (1)')).toBeVisible()
      await expect(dialog.getByRole('region', { name: 'Asset type for new symbols' })).toHaveCount(0)
      const save = dialog.getByRole('button', { name: 'Import 2 new' })
      await expect(save).toBeEnabled()
      const afterPreview = await mockStats()
      expect(afterPreview.count).toBe(2)
      expect(afterPreview.requests.map((r) => r.kind)).toEqual(['csv_mapping', 'csv_activity'])
      await expectNoOverflow(page)
      // A long amount must not push the table past the window's edge.
      expect(await dialog.locator('table').evaluate((table) => table.getBoundingClientRect().right - table.parentElement!.getBoundingClientRect().right)).toBeLessThanOrEqual(1)
      await dividendRow.scrollIntoViewIfNeeded()
      await page.screenshot({ path: testInfo.outputPath('row-types.png') })

      await save.click()
      await expect(dialog.getByText('Imported 3 transactions.')).toBeVisible()
      await expect(dialog.getByText('Line 6 · no amount')).toBeVisible()
      await expect(dialog.getByText('Line 8 · no date')).toHaveCount(0)
      await dialog.getByRole('button', { name: 'Done' }).click()
      await expect(dialog).toBeHidden()
      const entries = (await get(cookie, `/transactions?account_id=${accountID}&limit=50`)).data as Array<{ amount: string; asset_id: number; category_id: number | null }>
      expect(entries).toHaveLength(3)
      const assets = (await get(cookie, '/assets?kind=equity')).data as Array<{ id: number; symbol: string }>
      const securityID = assets.find((asset) => asset.symbol === symbol)?.id
      expect(securityID).toBeTruthy()
      const amounts = entries.map((entry) => `${entry.asset_id === securityID ? symbol : 'USD'} ${entry.amount}`).sort()
      expect(amounts).toEqual([`${symbol} 0.375`, 'USD -30', 'USD 30.08'].sort())
      const categories = (await get(cookie, '/categories')).data as Array<{ id: number; slug: string }>
      expect(entries.find((entry) => entry.amount === '30.08')?.category_id).toBe(categories.find((c) => c.slug === 'dividends')?.id)
      expect((await mockStats()).count).toBe(2)
    } finally {
      await releaseAI(lock, suite)
    }
  })

  test('keeps the valid row and fixes an uncertain activity inline without AI, then saves', async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const suite = `csv-inline-${testInfo.project.name}`
    await deleteThrowawayUsers(suite)
    const user = await createThrowawayUser({ suite, admin: true })
    await withQAClient((client) => client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id]))
    const lock = await lockAI()
    try {
      await resetMock()
      await withQAClient(async (client) => {
        await client.query('DELETE FROM ai_use_cases')
        await client.query('DELETE FROM ai_connections')
      })
      const cookie = await signin(user.email, user.password)
      const symbol = `QI${Date.now().toString(36).toUpperCase()}${testInfo.project.name.startsWith('mobile') ? 'M' : 'D'}`
      await call(cookie, 'POST', '/assets/ensure', { symbol, kind: 'equity', display_name: symbol })
      const accountName = `CSV Inline ${testInfo.project.name}`
      const account = await call(cookie, 'POST', '/accounts', {
        name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
      })
      const accountID = account.data.id
      const csv = [
        'Date,Description,Activity,Symbol,Quantity,Amount',
        `2026-11-23,Dividend reinvestment,Dividend,${symbol},0.5,-20.00`,
        `2026-11-23,Cash dividend,Dividend,${symbol},,5.00`,
      ].join('\n')
      await signIn(page, user.email, user.password)
      const dialog = await openImport(page, accountName)
      await chooseStatement(page, 'synthetic-local-activity.csv', csv)
      await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
      await expect(dialog.getByText('1 waiting for you', { exact: true })).toBeVisible()
      await expect(dialog.getByText('1 new', { exact: true })).toBeVisible()
      const select = dialog.getByLabel(/Activity for line 2/)
      await expect(select).toBeVisible()
      await expect(select).toHaveValue('')
      await expectInViewport(page, select)
      await expectNoOverflow(page)
      expect((await mockStats()).count).toBe(0)

      await select.selectOption('buy')
      await expect(dialog.getByText('2 new', { exact: true })).toBeVisible()
      await expect(dialog.getByLabel(/Activity for line 2/)).toHaveValue('buy')
      expect((await mockStats()).count).toBe(0)
      await expectNoOverflow(page)
      await testInfo.attach(`${testInfo.project.name}-csv-inline-choice`, {
        body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
      })

      await dialog.getByRole('button', { name: 'Import 2 new' }).click()
      await expect(dialog).toBeHidden()
      const entries = (await get(cookie, `/transactions?account_id=${accountID}&limit=50`)).data as Array<{ amount: string; asset_id: number }>
      expect(entries).toHaveLength(3)
      const assets = (await get(cookie, '/assets?kind=equity')).data as Array<{ id: number; symbol: string }>
      const securityID = assets.find((asset) => asset.symbol === symbol)?.id
      const amounts = entries.map((entry) => `${entry.asset_id === securityID ? symbol : 'USD'} ${entry.amount}`).sort()
      expect(amounts).toEqual([`${symbol} 0.5`, 'USD -20', 'USD 5'].sort())
      expect((await mockStats()).count).toBe(0)
    } finally {
      await releaseAI(lock, suite)
    }
  })
})
