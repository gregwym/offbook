import { writeFile } from 'node:fs/promises'
import { expect, test, type Locator, type Page } from '@playwright/test'
import pg from 'pg'
import { accountAction } from '../fixtures/accountRow.mjs'
import { qaDatabaseURL } from '../fixtures/env.mjs'
import { syntheticEquityStatementPDF } from '../fixtures/equity-statement.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, signin, withQAClient } from '../fixtures/state.mjs'
import { syntheticLongPDF } from '../fixtures/synthetic-statement.mjs'

const mockURL = process.env.QA_AI_MOCK_URL ?? 'http://localhost:18001'
const accountName = 'QA Progress Plan'

async function mock(path: string, body?: unknown) {
  const res = await fetch(`${mockURL}/control/${path}`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body ?? {}),
  })
  if (!res.ok) throw new Error(`mock ${path}: HTTP ${res.status}`)
}

async function requests(): Promise<number> {
  return (await (await fetch(`${mockURL}/control/stats`)).json() as { count: number }).count
}

async function send(page: Page, name: string, buffer: Buffer): Promise<Locator> {
  await page.goto('/accounts')
  await accountAction(page, 'Import transactions', accountName)
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('File', { exact: true }).setInputFiles({ name, mimeType: 'application/pdf', buffer })
  await dialog.getByRole('button', { name: 'Send & preview' }).click()
  return dialog
}

const close = async (dialog: Locator) => {
  await dialog.getByRole('button', { name: 'Close', exact: true }).first().click()
  await expect(dialog).toBeHidden()
}

test('a statement stays in sight while it is read, when it is ready and when it fails', async ({ page }, testInfo) => {
  test.setTimeout(180_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `import-progress-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite })
  const lock = new pg.Client({ connectionString: qaDatabaseURL() })
  await lock.connect()
  await lock.query('SELECT pg_advisory_lock(960960)')
  const shot = (name: string) => page.screenshot({ path: testInfo.outputPath(`${name}.png`) })
  try {
    await mock('reset')
    await withQAClient(async (client) => {
      await client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id])
      await client.query('DELETE FROM ai_use_cases')
      await client.query('DELETE FROM ai_connections')
    })
    const cookie = await signin(user.email, user.password)
    const conn = await call(cookie, 'POST', '/ai/connections', {
      name: 'QA Synthetic Mock', protocol: 'openai', endpoint: 'http://ai-mock:8099/v1', api_key: 'qa-synthetic-key',
    })
    await call(cookie, 'PUT', '/ai/use-cases/statement_extraction', { connection_id: conn.data.id, model: 'gpt-6-luna', effort: 'high' })
    const account = await call(cookie, 'POST', '/accounts', {
      name: accountName, institution_slug: 'manual', account_type: 'investment', currency: 'USD',
    })
    const home = `/accounts/${account.data.id}`
    await signIn(page, user.email, user.password)

    // The check is over within a moment. The database keeps the result of this
    // one until the test releases it, so the server itself reports the step.
    await lock.query('SELECT pg_advisory_lock(960961)')
    await withQAClient(async (client) => {
      await client.query(`CREATE OR REPLACE FUNCTION qa_hold_check() RETURNS trigger LANGUAGE plpgsql AS
        $$ BEGIN PERFORM pg_advisory_xact_lock(960961); RETURN NEW; END $$`)
      await client.query('DROP TRIGGER IF EXISTS qa_hold_check ON ingestion_jobs')
      await client.query(`CREATE TRIGGER qa_hold_check BEFORE UPDATE ON ingestion_jobs FOR EACH ROW
        WHEN (NEW.status = 'extracted' AND NEW.account_id = ${Number(account.data.id)}) EXECUTE FUNCTION qa_hold_check()`)
    })

    // 1. A long statement: the steps show at once and without scrolling, and
    // every tab follows the reading after the window closes.
    await mock('config', { delay_ms: 4000, long: { rows: 15, max_rows: 30 } })
    const dialog = await send(page, 'long-statement.pdf', syntheticLongPDF({ pages: 6, rows: 15 }))
    const steps = dialog.getByRole('list', { name: 'Import progress' })
    await expect(steps).toBeInViewport({ ratio: 1 })
    await expect(dialog.getByText(/You can close this window/)).toBeInViewport({ ratio: 1 })
    await expectNoOverflow(page)
    await shot('1-reading-window')
    await close(dialog)

    const imports = page.getByRole('list', { name: 'Statement imports' })
    for (const tab of ['', '/holdings', '/reconciliation']) {
      await page.goto(home + tab)
      await expect(imports).toContainText('long-statement.pdf')
      await expect(imports).toBeInViewport({ ratio: 1 })
      await expectNoOverflow(page)
    }
    await page.goto(home)
    await expect(imports).toContainText(/2 of 6 pages/, { timeout: 10_000 })
    await shot('2-reading-account')
    await expect(imports).toContainText('Checking “long-statement.pdf”', { timeout: 30_000 })
    await imports.getByRole('button', { name: 'Show progress' }).click()
    await expect(steps.getByRole('listitem').filter({ hasText: 'Check' })).toHaveAttribute('aria-current', 'step')
    await expect(steps).toBeInViewport({ ratio: 1 })
    await shot('2-checking-window')
    await lock.query('SELECT pg_advisory_unlock(960961)')
    await expect(dialog.getByText('90 rows read')).toBeVisible()
    await close(dialog)
    await page.reload()
    await expect(imports).toContainText('“long-statement.pdf” is ready to review', { timeout: 30_000 })
    await shot('3-ready')
    await imports.getByRole('button', { name: 'Review' }).click()
    // Six pages of fifteen lines in three requests, checked against the total.
    await expect(dialog.getByText('90 rows read')).toBeVisible()
    await expect(dialog.getByText('6 / 6')).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Import 90 new' })).toBeEnabled()
    expect(await requests()).toBe(3)
    await dialog.getByRole('button', { name: 'Import 90 new' }).click()
    await expect(dialog).toBeHidden()
    await expect(imports).toBeHidden()
    expect((await call(cookie, 'GET', `/transactions?limit=1&account_id=${account.data.id}`)).total).toBeGreaterThanOrEqual(90)

    // 2. A reading that fails says so on the account and stays in the history.
    await mock('reset')
    await mock('config', { long: { rows: 15, max_rows: 1 } })
    await close(await send(page, 'cut-off.pdf', syntheticLongPDF({ pages: 1, rows: 15 })))
    await page.goto(`${home}/holdings`)
    await expect(imports).toContainText(/Could not read “cut-off.pdf”.*Nothing was saved/, { timeout: 15_000 })
    await expectNoOverflow(page)
    await shot('4-failed')
    await imports.getByRole('button', { name: 'Try again' }).click()
    // The page was loaded again, so the file is gone. The window asks for it.
    const alert = dialog.getByRole('alert')
    const fileBox = dialog.getByLabel('File', { exact: true })
    const sendButton = dialog.getByRole('button', { name: 'Send & preview' })
    await expect(alert).toContainText(/Choose “cut-off.pdf” again.*ended before the statement was complete/)
    await expect(alert).toBeInViewport({ ratio: 1 })
    await expect(fileBox).toBeInViewport({ ratio: 1 })
    await expect(sendButton).toBeInViewport({ ratio: 1 })
    await expect(dialog.getByRole('button', { name: 'Import', exact: true })).toBeHidden()
    await expectNoOverflow(page)
    await shot('5-failed-window')
    await dialog.getByRole('heading', { name: 'Could not be read' }).scrollIntoViewIfNeeded()
    await shot('6-history')
    await close(dialog)
    await imports.getByRole('button', { name: 'Dismiss' }).click()
    await expect(imports).toBeHidden()
    await page.reload()
    await page.getByRole('button', { name: 'Import', exact: true }).click()
    await expect(dialog.getByRole('heading', { name: 'Could not be read' })).toBeVisible()
    await expect(imports).toBeHidden()

    // The history starts another try. It fails too, with the file at hand.
    const path = testInfo.outputPath('cut-off.pdf')
    const statement = syntheticLongPDF({ pages: 1, rows: 15 })
    await writeFile(path, statement)
    const choose = async () => {
      const chooser = page.waitForEvent('filechooser')
      await fileBox.click()
      await (await chooser).setFiles(path)
    }
    const chosen = () => fileBox.evaluate((input: HTMLInputElement) => input.files?.[0]?.name)
    await dialog.getByRole('button', { name: 'Try again' }).click()
    await expect(alert).toContainText('Choose “cut-off.pdf” again')
    await expect(alert).toBeInViewport({ ratio: 1 })
    await choose()
    await sendButton.click()
    await expect(alert).toContainText('“cut-off.pdf” is still here', { timeout: 15_000 })
    await expect(sendButton).toBeEnabled()
    await close(dialog)

    // Try again on the account has it as well, and sends it after the click.
    await imports.getByRole('button', { name: 'Try again' }).click()
    await expect(alert).toContainText('“cut-off.pdf” is still here')
    expect(await chosen()).toBe('cut-off.pdf')
    await expect(sendButton).toBeEnabled()
    await expectNoOverflow(page)
    await shot('7-file-at-hand')
    await mock('reset')
    await mock('config', { long: { rows: 15, max_rows: 30 } })
    expect(await requests()).toBe(0)
    await sendButton.click()
    await expect(dialog.getByText('15 rows read')).toBeVisible({ timeout: 20_000 })
    expect(await requests()).toBe(1)
    await shot('8-read-again')
    await dialog.getByRole('button', { name: 'Discard preview' }).click()
    await expect(dialog.getByText('Preview discarded.')).toBeVisible()

    // A file that was saved again has to be chosen again, under the same name.
    await writeFile(path, Buffer.concat([statement, Buffer.from('\n')]))
    await sendButton.click()
    await expect(alert).toContainText('changed or moved after you chose it')
    await choose()
    await expect(alert).toBeHidden()
    expect(await chosen()).toBe('cut-off.pdf')
    await expect(sendButton).toBeEnabled()
    await close(dialog)
    await expect(imports).toBeHidden()

    // 3. An equity plan statement that does not add up is not sent until the
    // owner says so.
    await mock('reset')
    await send(page, 'plan-summary.pdf', syntheticEquityStatementPDF('ACME', '15', '36.000000'))
    await expect(alert).toContainText(/could not read this equity plan statement on its own.*Nothing was sent to AI/)
    await expect(alert).toBeInViewport({ ratio: 1 })
    expect(await requests()).toBe(0)
    await expectNoOverflow(page)
    await shot('9-ask-before-ai')
    await dialog.getByRole('button', { name: 'Send to AI & preview' }).click()
    await expect(dialog.getByText('Statement preview')).toBeVisible({ timeout: 20_000 })
    expect(await requests()).toBe(1)
  } finally {
    await mock('reset').catch(() => undefined)
    await lock.query('SELECT pg_advisory_unlock(960961)').catch(() => undefined)
    await withQAClient((client) => client.query('DROP FUNCTION IF EXISTS qa_hold_check() CASCADE')).catch(() => undefined)
    await withQAClient(async (client) => {
      await client.query('DELETE FROM ai_use_cases')
      await client.query('DELETE FROM ai_connections')
    }).catch(() => undefined)
    await lock.query('SELECT pg_advisory_unlock(960960)').catch(() => undefined)
    await lock.end().catch(() => undefined)
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})
