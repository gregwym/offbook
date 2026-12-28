import { expect, test, type Page } from '@playwright/test'
import pg from 'pg'
import { qaDatabaseURL } from '../fixtures/env.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, get, post, signin, withQAClient } from '../fixtures/state.mjs'
import { syntheticPhoto } from '../fixtures/synthetic-statement.mjs'

// A card statement is compared with the ledger line by line. What the bank
// sent twice leaves the balance in one step and comes back with undo (ADR 0052).

const mockURL = process.env.QA_AI_MOCK_URL ?? 'http://localhost:18001'
const control = async (path: string, body?: unknown) => {
  const res = await fetch(`${mockURL}/control/${path}`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body ?? {}) })
  if (!res.ok) throw new Error(`mock ${path}: HTTP ${res.status}`)
}

const row = (date: string, amount: string, description: string) => ({ date, amount, description, confidence: 0.98, page: 1, source_text: `${date} ${description} ${amount}` })
const rows = [
  row('2026-03-02', '-120.00', 'Shoe Shop'),
  row('2026-03-05', '-40.00', 'Corner Grocer'),
  row('2026-03-05', '-40.00', 'Corner Grocer'),
  row('2026-03-08', '-35.00', 'Tailor'),
  row('2026-03-12', '-20.00', 'Book Shop'),
]
const march = {
  statement: { institution: 'Example Card', account_type: 'credit_card', currency: 'USD', page_count: 1, period_start: '2026-03-01', period_end: '2026-03-31', closing_date: '2026-03-31' },
  pages: [{ page: 1, kind: 'transactions', rows_count: rows.length, complete: true }],
  rows,
  summary: { opening: '0.00', net: '-255.00', closing: '-255.00' },
  closing_balance: '-255.00', statement_date: '2026-03-31',
}

test('a card statement takes out what the bank sent twice', async ({ page }, testInfo) => {
  test.setTimeout(360_000) // can wait for the lock below
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `card-statement-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  // The AI settings and the mock belong to the whole instance.
  const lock = new pg.Client({ connectionString: qaDatabaseURL() })
  await lock.connect()
  await lock.query('SELECT pg_advisory_lock(960960)')
  const clearAI = () => withQAClient(async (client: pg.Client) => {
    await client.query('DELETE FROM ai_use_cases')
    await client.query('DELETE FROM ai_connections')
  })
  try {
    await clearAI()
    await control('reset')
    await control('config', { statement: march })
    const cookie = await signin(user.email, user.password)
    const connection = await call(cookie, 'POST', '/ai/connections', { name: 'QA Synthetic Mock', protocol: 'openai', endpoint: 'http://ai-mock:8099/v1', api_key: 'qa-synthetic-key' })
    await call(cookie, 'PUT', '/ai/use-cases/statement_extraction', { connection_id: connection.data.id, model: 'gpt-6-luna', effort: 'high' })
    const card = await post(cookie, '/accounts', { name: 'QA Card', institution_slug: 'manual', account_type: 'credit_card', currency: 'USD' })
    const id = card.data.id as number
    const booked = [['2026-03-02', '-120', 'Shoe Shop'], ['2026-03-06', '-120', 'Shoe Shop'], ['2026-03-05', '-40', 'Corner Grocer'], ['2026-03-05', '-40', 'Corner Grocer'], ['2026-03-08', '-35', 'Tailor'], ['2026-03-11', '-35', 'Tailor'], ['2026-03-15', '-9', 'Kiosk']]
    for (const [transaction_date, amount, description] of booked) await post(cookie, '/transactions', { account_id: id, transaction_date, amount, description })
    const balance = async () => Number((await get(cookie, `/accounts/${id}`)).data.balance)
    const listed = async () => (await get(cookie, `/transactions?account_id=${id}&limit=50`)).data.filter((t: { kind: string }) => t.kind === 'flow').map((t: { description: string }) => t.description).sort()
    expect(await balance()).toBe(-399)

    await signIn(page, user.email, user.password)
    await page.goto(`/accounts/${id}/reconciliation`)
    await page.getByRole('button', { name: 'Import statement' }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('File', { exact: true }).setInputFiles({ name: 'march.png', mimeType: 'image/png', buffer: syntheticPhoto(suite) })
    await dialog.getByRole('button', { name: 'Send & preview' }).click()

    const missing = dialog.getByRole('region', { name: 'Not on this statement' })
    await expect(missing).toContainText('Not on this statement (3)', { timeout: 20_000 })
    const group = missing.getByRole('checkbox', { name: 'Leave out all 2 repeated entries · −$155.00' })
    await expect(group).toBeChecked()
    await expect(missing.getByRole('checkbox', { name: /Kiosk.*No similar line/ })).not.toBeChecked()
    await expect(dialog.getByRole('region', { name: 'Already in your ledger?' })).toHaveCount(0)
    await expect(dialog.getByText('1 new')).toBeVisible()
    await expectNoOverflow(page)
    await missing.scrollIntoViewIfNeeded()
    await shot(page, 'not-listed', testInfo)
    // One click for the group, and back.
    await group.click()
    await expect(group).not.toBeChecked()
    await expect(dialog.getByRole('button', { name: 'Save statement', exact: true })).toBeEnabled()
    await group.click()
    await expect(group).toBeChecked()
    expect(await balance()).toBe(-399)

    await dialog.getByRole('button', { name: 'Save statement, leave out 2' }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    expect(await balance()).toBe(-255)
    const counted = ['Book Shop', 'Corner Grocer', 'Corner Grocer', 'Kiosk', 'Shoe Shop', 'Tailor']
    expect(await listed()).toEqual(counted)

    await page.getByRole('button', { name: 'Import statement' }).click()
    const entry = page.getByRole('region', { name: 'Import history' }).getByRole('listitem').filter({ hasText: 'march.png' })
    await expect(entry).toContainText('1 imported · 4 duplicate · 2 left out')
    await entry.getByRole('button', { name: 'Undo import' }).click()
    await expect(entry).toContainText('The 2 entries it left out count again.')
    await expectNoOverflow(page)
    await entry.scrollIntoViewIfNeeded()
    await shot(page, 'undo', testInfo)
    await entry.getByRole('button', { name: 'Yes, undo import' }).click()
    await expect(entry).toContainText(/Undone/)
    expect(await balance()).toBe(-399)
    expect(await listed()).toEqual(booked.map(([, , name]) => name).sort())
  } finally {
    await control('reset').catch(() => undefined)
    await clearAI().catch(() => undefined)
    await lock.query('SELECT pg_advisory_unlock(960960)').catch(() => undefined)
    await lock.end().catch(() => undefined)
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})

async function shot(page: Page, name: string, info: { project: { name: string }; outputPath: (name: string) => string }) {
  await page.screenshot({ path: process.env.SHOT ? `${process.env.SHOT}-${name}-${info.project.name}.png` : info.outputPath(`${name}.png`) })
}
