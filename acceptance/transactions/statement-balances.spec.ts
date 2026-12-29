import { expect, test, type Page } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'
import { withoutAI } from '../fixtures/statementAI.mjs'

// Files alone keep a bank account right: the balance column settles it, the
// files can come in any order, and one adjustment covers what is missing
// between two of them (ADR 0051).

const june = [
  'Date,Description,Amount,Balance',
  '2026-06-30,June Rent,-900.00,"1,100.00"',
  '2026-06-15,June Payroll,1500.00,"2,000.00"',
  '2026-06-01,June Grocer,-20.00,500.00',
].join('\n')
// 10.00 went out between the two files without a line in either.
const may = [
  'Date,Description,Amount,Balance',
  '2026-05-31,May Cafe,-5.00,530.00',
  '2026-05-09,May Grocer,-30.00,535.00',
].join('\n')

withoutAI(test)

test('balances come from the files, in any order', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `balances-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const acct = await post(cookie, '/accounts', {
    name: 'File Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })
  const id = acct.data.id as number
  const balance = async () => Number((await get(cookie, `/accounts/${id}`)).data.balance)

  await signIn(page, user.email, user.password)
  await page.goto(`/accounts/${id}/reconciliation`)

  // The newer file first.
  await preview(page, 'june.csv', june)
  const plan = page.getByRole('region', { name: 'Statement holdings' })
  await expect(plan).toContainText('Closing balance $1,100.00')
  await expect(plan).toContainText('from the “Balance” column')
  await expect(plan).toContainText(/Account balance\$0\.00 → \$1,100\.00/)
  await expect(plan).toContainText(/Opening balance · .*\$520\.00/)
  await expect(plan).not.toContainText('Adjustment')
  await expectNoOverflow(page)
  await save(page, 'Import 3 new')
  await expect.poll(balance).toBe(1100)

  // An older one moves the opening and leaves today's balance alone.
  await preview(page, 'may.csv', may)
  await expect(plan).toContainText(/Account balance\$1,100\.00 \(unchanged\)/)
  await expect(plan).toContainText(/Opening balance · .*\$520\.00 → \$565\.00/)
  await expect(plan).toContainText(/Adjustment · .*−\$10\.00/)
  await expect(page.getByRole('checkbox', { name: /closing balance|entire period/ })).toHaveCount(0)
  await expectNoOverflow(page)
  await plan.scrollIntoViewIfNeeded()
  await page.screenshot({ path: process.env.SHOT ? `${process.env.SHOT}-plan-${testInfo.project.name}.png` : testInfo.outputPath('plan.png') })
  await save(page, 'Import 2 new')
  await expect(page.getByLabel('USD ledger and report')).toContainText('Matched')
  expect(await balance()).toBe(1100)

  // The missing payment takes the adjustment's place.
  await post(cookie, '/transactions', { account_id: id, amount: '-10', description: 'Cash machine', transaction_date: '2026-06-03' })
  expect(await balance()).toBe(1100)
  await page.reload()
  await page.getByText(/Balance history/).click()
  await expect(page.getByText('Opening balance', { exact: true }).first()).toBeVisible()
  await expect(page.getByText('Adjustment', { exact: true })).toHaveCount(0)
  await expectNoOverflow(page)

  // The older file can go again while the newer one stays.
  await page.getByRole('button', { name: 'Import statement' }).click()
  const entry = page.getByRole('region', { name: 'Import history' }).getByRole('listitem').filter({ hasText: 'may.csv' })
  await entry.getByRole('button', { name: 'Undo import' }).click()
  await entry.getByRole('button', { name: 'Yes, undo import' }).click()
  await expect(entry).toContainText(/Undone .* 2 transactions removed/)
  expect(await balance()).toBe(1100)
})

async function preview(page: Page, name: string, body: string) {
  await page.getByRole('button', { name: 'Import statement' }).click()
  await page.locator('input[type="file"]').setInputFiles({ name, mimeType: 'text/csv', buffer: Buffer.from(body) })
  await page.getByRole('button', { name: 'Preview', exact: true }).click()
}

async function save(page: Page, name: string) {
  await page.getByRole('button', { name }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
}
