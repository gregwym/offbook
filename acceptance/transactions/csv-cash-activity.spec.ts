import { expect, test, type Page } from '@playwright/test'
import pg from 'pg'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { qaDatabaseURL } from '../fixtures/env.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, get, signin, withQAClient } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { txRow } from '../fixtures/transactionRow.mjs'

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

// Money in a brokerage file with a word that no rule knows: AI reads it in the
// one request of the preview, the owner can change it, and the entry is filed
// and named by what it was.
test.describe('CSV money with an unknown activity word', () => {
  test('shows what AI read, takes a change, and keeps moved money out of spending', async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const suite = `csv-money-${testInfo.project.name}`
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
      const accountName = `CSV Money ${testInfo.project.name}`
      const account = await call(cookie, 'POST', '/accounts', {
        name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
      })
      const csv = [
        'Date,Description,Activity,Symbol,Quantity,Amount',
        '2026-12-13,Transfer from Example Bank,Interest Income,,,5.25',
        '2026-12-14,Example Savings,Online Transfer,,,-300.00',
        '2026-12-15,Example Checking,Electronic Credit,,,400.00',
        '2026-12-16,Welcome offer,Bonus,,,100.00',
        '2026-12-17,Example Shop,Card Activity,,,-12.00',
      ].join('\n')
      await configureMock({
        // AI takes the money out for a fee, and does not know the last line.
        csv_activities: [
          { line: 2, activity: 'interest' }, { line: 3, activity: 'fee' },
          { line: 4, activity: 'deposit' }, { line: 5, activity: 'reward' },
        ],
      })

      await signIn(page, user.email, user.password)
      const dialog = await openImport(page, accountName)
      await chooseStatement(page, 'synthetic-money.csv', csv)
      await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
      await expect(dialog.getByText('5 new', { exact: true })).toBeVisible({ timeout: 20_000 })
      const row = (name: string) => dialog.locator('tbody tr').filter({ hasText: name })
      await expect(row('Transfer from Example Bank')).toContainText('Interest · read by AI · Change')
      await expect(row('Example Savings')).toContainText('Fee · read by AI · Change')
      await expect(row('Example Checking')).toContainText('Deposit · read by AI · Change')
      await expect(row('Welcome offer')).toContainText('Reward · read by AI · Change')
      // Nobody knows this one: the file's own word stays, and nothing is asked.
      await expect(row('Example Shop')).toContainText('“Card Activity” in the file · Change')
      await expect(dialog.getByText(/waiting for you|need an activity/)).toHaveCount(0)
      expect((await mockStats()).requests.map((r) => r.kind)).toEqual(['csv_file'])
      await expectNoOverflow(page)
      await row('Example Shop').scrollIntoViewIfNeeded()
      await page.screenshot({ path: testInfo.outputPath('money-kinds.png') })

      await dialog.getByRole('button', { name: 'Change activity for line 3' }).click()
      await dialog.getByLabel('Activity for line 3').selectOption('transfer')
      await expect(dialog.getByLabel('Activity for line 3')).toHaveValue('transfer')
      await expect(dialog.getByLabel('Activity for line 3')).toBeEnabled()
      // The unknown one can be opened too, with nothing chosen for it.
      await dialog.getByRole('button', { name: 'Change activity for line 6' }).click()
      await expect(dialog.getByLabel('Activity for line 6')).toHaveValue('')
      await expectNoOverflow(page)

      await dialog.getByRole('button', { name: 'Import 5 new' }).click()
      await expect(dialog).toBeHidden()
      expect((await mockStats()).requests.filter((r) => r.kind === 'csv_file')).toHaveLength(1)

      const categories = (await get(cookie, '/categories')).data as Array<{ id: number; slug: string }>
      const entries = (await get(cookie, `/transactions?account_id=${account.data.id}&limit=50`)).data as Array<{ amount: string; category_id: number | null; csv_display_name?: string }>
      const filed = Object.fromEntries(entries.map((entry) => [entry.amount, categories.find((c) => c.id === entry.category_id)?.slug ?? '']))
      expect(filed).toEqual({ '5.25': 'interest', '-300': 'transfer', '400': 'transfer', '100': 'rewards', '-12': '' })
      expect(entries.find((entry) => entry.amount === '5.25')?.csv_display_name).toBe('Interest from Example Bank')

      await page.goto('/transactions?period=all')
      await expect(txRow(page, 'Transfer from Example Bank').getByText('Interest from Example Bank', { exact: true })).toBeVisible()
      await expectNoOverflow(page)
      await page.screenshot({ path: testInfo.outputPath('money-list.png') })

      // 5.25 and 100 came in, 12 went out. What moved is neither.
      await page.goto('/insights?period=custom&from=2026-12-01&to=2026-12-31')
      const cashFlow = page.getByRole('region', { name: 'Cash flow', exact: true })
      await expect(cashFlow).toContainText('Income$105.25')
      await expect(cashFlow).toContainText('Spending$12.00')
      await page.screenshot({ path: testInfo.outputPath('money-report.png') })
    } finally {
      await releaseAI(lock, suite)
    }
  })
})
