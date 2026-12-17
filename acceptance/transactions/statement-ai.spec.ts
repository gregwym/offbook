import { expect, test, type Page } from '@playwright/test'
import pg from 'pg'
import { acceptanceAPIURL, acceptanceBaseURL, qaDatabaseURL } from '../fixtures/env.mjs'
import { createThrowawayUser, deleteThrowawayUsers, signin, withQAClient } from '../fixtures/state.mjs'
import { syntheticHybridPDF, syntheticPhoto } from '../fixtures/synthetic-statement.mjs'

const mockURL = process.env.QA_AI_MOCK_URL ?? 'http://localhost:18001'

async function api(cookie: string, method: string, path: string, body?: unknown) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, {
    method,
    headers: { 'content-type': 'application/json', cookie },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const text = await res.text()
  let json: any = null
  try { json = text ? JSON.parse(text) : null } catch { /* keep null */ }
  if (!res.ok) throw new Error(`${method} ${path}: HTTP ${res.status} ${text}`)
  return json
}

async function resetMock(delayMs = 0) {
  let res = await fetch(`${mockURL}/control/reset`, { method: 'POST' })
  if (!res.ok) throw new Error(`mock reset: HTTP ${res.status}`)
  res = await fetch(`${mockURL}/control/config`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ delay_ms: delayMs }),
  })
  if (!res.ok) throw new Error(`mock config: HTTP ${res.status}`)
}

async function mockStats(): Promise<{ count: number; requests: any[] }> {
  const res = await fetch(`${mockURL}/control/stats`)
  if (!res.ok) throw new Error(`mock stats: HTTP ${res.status}`)
  return res.json() as Promise<{ count: number; requests: any[] }>
}

async function signInUI(page: Page, email: string, password: string) {
  await page.goto('/signin')
  await page.getByLabel(/email/i).fill(email)
  await page.getByLabel(/password/i).fill(password)
  await page.getByRole('button', { name: /sign in/i }).click()
  await page.waitForURL(/\/insights|\/h\/insights|\/accounts/)
}

type Entry = 'transactions' | 'accounts' | 'reconciliation'

async function openImport(page: Page, entry: Entry, accountID: number, accountName: string) {
  if (entry === 'transactions') {
    await page.goto('/transactions')
    await page.getByRole('button', { name: /^Import$/ }).first().click()
    const dialog = page.getByRole('dialog')
    await expect(dialog).toBeVisible()
    await dialog.locator('select').first().selectOption({ label: accountName })
    return dialog
  }
  if (entry === 'accounts') {
    await page.goto('/accounts')
    await page.locator(`button[aria-label="Import transactions into ${accountName}"]:visible`).first().click()
  } else {
    await page.goto(`/accounts/${accountID}/reconciliation`)
    await page.getByRole('button', { name: 'Import statement' }).click()
  }
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  return dialog
}

async function closeImport(page: Page) {
  const dialog = page.getByRole('dialog')
  if (await dialog.isVisible().catch(() => false)) {
    await dialog.getByRole('button', { name: 'Close', exact: true }).last().click()
  }
  await expect(page.getByRole('dialog')).toBeHidden()
}

const accountName = 'QA Statement Checking'

test('global statement extraction works across entries, upload limits, resume and hybrid PDF', async ({ page }, testInfo) => {
  test.setTimeout(360_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `stmt-ai-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite })
  await withQAClient((client) => client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id]))

  // Serialize desktop and mobile projects on the instance-wide AI tables.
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
    const connReply = await api(cookie, 'POST', '/ai/connections', {
      name: 'QA Synthetic Mock', protocol: 'openai', endpoint: 'http://ai-mock:8099/v1', api_key: 'qa-synthetic-key',
    })
    const connID = connReply.data.id
    await api(cookie, 'PUT', '/ai/use-cases/statement_extraction', {
      connection_id: connID, model: 'gpt-6-luna', effort: 'high', revision: 0, confirmed: true,
    })
    const accountReply = await api(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })
    const accountID = accountReply.data.id
    await signInUI(page, user.email, user.password)

    // 1. The same file flow works from Transactions, Accounts and Reconciliation.
    await resetMock()
    let callNumber = 0
    for (const entry of ['transactions', 'accounts', 'reconciliation'] as Entry[]) {
      const dialog = await openImport(page, entry, accountID, accountName)
      await dialog.getByLabel('File', { exact: true }).setInputFiles({
        name: `synthetic-${entry}.png`, mimeType: 'image/png', buffer: syntheticPhoto(entry),
      })
      await expect(dialog.getByText('Send to this destination')).toBeVisible()
      await expect(dialog.getByText('QA Synthetic Mock')).toBeVisible()
      await expect(dialog.getByText('gpt-6-luna')).toBeVisible()
      await expect(dialog.getByText(/The entire original photo will be sent to ai-mock:8099/)).toBeVisible()
      await expect(dialog.getByText(/Nothing is posted to your ledger yet/)).toBeVisible()
      const beforeSend = await mockStats()
      expect(beforeSend.count).toBe(callNumber)
      await dialog.getByRole('button', { name: 'Send & preview' }).click()
      await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
      await expect(dialog.getByText('Example Bank')).toBeVisible()
      await expect(dialog.getByRole('button', { name: 'Import 1 new' })).toBeDisabled()
      await dialog.getByRole('checkbox', { name: /reviewed the flagged rows/i }).check()
      await expect(dialog.getByRole('button', { name: 'Import 1 new' })).toBeEnabled()
      callNumber++
      const sent = await mockStats()
      expect(sent.count).toBe(callNumber)
      expect(sent.requests[callNumber - 1]).toMatchObject({ path: '/v1/chat/completions', model: 'gpt-6-luna', effort: 'high', pages: 1, has_image: true })
      await expect(dialog.getByRole('button', { name: 'Discard preview' })).toBeVisible()
      await dialog.getByRole('button', { name: 'Discard preview' }).click()
      await expect(dialog.getByText('Preview discarded. Nothing was posted to your ledger.')).toBeVisible()
      await closeImport(page)
      expect((await mockStats()).count).toBe(callNumber)
      await testInfo.attach(`statement-${entry}-${testInfo.project.name}`, {
        body: await page.screenshot({ fullPage: false }), contentType: 'image/png',
      })
    }

    // 2. More than 60 seconds in flight, modal closed and resumed: one job,
    // one receiver request, and the same preview appears.
    await resetMock(65_000)
    let dialog = await openImport(page, 'transactions', accountID, accountName)
    await dialog.getByLabel('File', { exact: true }).setInputFiles({
      name: 'synthetic-slow.png', mimeType: 'image/png', buffer: syntheticPhoto('slow'),
    })
    await expect(dialog.getByText('Send to this destination')).toBeVisible()
    const slowStarted = Date.now()
    await dialog.getByRole('button', { name: 'Send & preview' }).click()
    await expect(dialog.getByText(/^Job #/)).toBeVisible({ timeout: 10_000 })
    await closeImport(page)
    await page.waitForTimeout(2_000)
    expect((await mockStats()).count).toBe(1)
    dialog = await openImport(page, 'transactions', accountID, accountName)
    const resume = dialog.getByRole('button', { name: 'Resume preview' })
    await expect(resume).toBeVisible({ timeout: 10_000 })
    await resume.click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 90_000 })
    expect(Date.now() - slowStarted).toBeGreaterThanOrEqual(60_000)
    await expect(dialog.getByText('Example Bank')).toBeVisible()
    const afterSlow = await mockStats()
    expect(afterSlow.count).toBe(1)
    expect(afterSlow.requests[0]).toMatchObject({ model: 'gpt-6-luna', effort: 'high', pages: 1, has_image: true })
    await dialog.getByRole('button', { name: 'Discard preview' }).click()
    await closeImport(page)

    // 3. The same Nginx upload path rejects a whole request over 16 MiB with
    // 413 before reaching the model.
    await resetMock()
    const settings = await api(cookie, 'GET', '/ai/settings')
    const oversized = syntheticHybridPDF({ padBytes: 17 * 1024 * 1024 })
    const form = new FormData()
    form.append('file', new Blob([oversized], { type: 'application/pdf' }), 'oversized-synthetic.pdf')
    form.append('consent', 'true')
    form.append('config_version', settings.data.version)
    const tooLarge = await fetch(`${acceptanceBaseURL()}/api/v1/accounts/${accountID}/transactions/import/extract`, {
      method: 'POST', headers: { cookie }, body: form,
    })
    expect(tooLarge.status).toBe(413)
    expect((await mockStats()).count).toBe(0)

    // 4. A hybrid PDF above 1 MiB goes through Nginx and the non-root backend
    // image: page 1 text plus page 2 image-only are rendered locally, sent as
    // page images + readable text, previewed and committed without calls on commit.
    const hybrid = syntheticHybridPDF({ padBytes: 1_150_000 })
    expect(hybrid.length).toBeGreaterThan(1024 * 1024)
    dialog = await openImport(page, 'accounts', accountID, accountName)
    await dialog.getByLabel('File', { exact: true }).setInputFiles({
      name: 'synthetic-hybrid.pdf', mimeType: 'application/pdf', buffer: hybrid,
    })
    await expect(dialog.getByText(/All pages and readable text will be sent to ai-mock:8099/)).toBeVisible()
    await dialog.getByRole('button', { name: 'Send & preview' }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 30_000 })
    await expect(dialog.getByText('Example Bank')).toBeVisible()
    await expect(dialog.getByText('2 / 2')).toBeVisible()
    await expect(dialog.getByText(/Page 2 has no readable text layer/)).toBeVisible()
    const hybridStats = await mockStats()
    expect(hybridStats.count).toBe(1)
    expect(hybridStats.requests[0]).toMatchObject({ model: 'gpt-6-luna', effort: 'high', pages: 2, has_image: true })
    await expect(dialog.getByRole('button', { name: 'Import 1 new' })).toBeDisabled()
    await dialog.getByRole('checkbox', { name: /reviewed the flagged rows/i }).check()
    await dialog.getByRole('button', { name: 'Import 1 new' }).click()
    await expect(page.getByRole('dialog')).toBeHidden()
    const txns = await api(cookie, 'GET', '/transactions?limit=50')
    expect((txns.data as { description: string }[]).some((t) => t.description === 'Coffee')).toBe(true)
    expect((await mockStats()).count).toBe(1)
    await testInfo.attach(`statement-hybrid-${testInfo.project.name}`, {
      body: await page.screenshot({ fullPage: false }), contentType: 'image/png',
    })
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
