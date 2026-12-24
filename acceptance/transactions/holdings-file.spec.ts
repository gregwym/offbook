import { expect, test, type Page } from '@playwright/test'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { createThrowawayUser } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'

// A brokerage's positions export says what the account holds on one day (#720).
// Importing it saves those quantities as that day's report; the owner then
// settles the differences together and the account shows the holdings.

const positions = [
  '"Positions for account ...123 as of 03:00 PM ET, 2026-06-30"',
  '',
  'Symbol,Description,Quantity,Price,Market Value,Cost Basis',
  'QAHA,Sample Fund,12.5,$100.00,"$1,250.00","$1,000.00"',
  'QAHB,Sample Stock,3,$20.00,$60.00,$45.00',
  'Account Total,,,,"$1,310.00","$1,045.00"',
].join('\n')

test('a holdings file becomes the holdings of an account', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `hold-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  await post(cookie, '/accounts', { name: 'QA Brokerage', institution_slug: 'manual', account_type: 'investment', currency: 'USD' })

  await page.goto('/signin')
  await page.getByLabel(/email/i).fill(user.email)
  await page.getByLabel(/password/i).fill(user.password)
  await page.getByRole('button', { name: /sign in/i }).click()
  await page.waitForURL(/\/insights|\/accounts/)

  await page.goto('/accounts')
  await preview(page, positions)
  const found = page.getByRole('region', { name: 'Statement holdings' })
  await expect(found).toContainText('QAHA')
  await expect(found).toContainText('QAHB')
  await expect(found).not.toContainText('Account Total')
  await expect(page.getByText('2 holdings read')).toBeVisible()
  await expectNoOverflow(page)
  await page.getByRole('button', { name: 'Save holdings' }).click()
  await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()

  const accounts = await (await fetch(`${acceptanceAPIURL()}/accounts`, { headers: { cookie } })).json()
  await page.goto(`/accounts/${accounts.data[0].id}/reconciliation`)
  await page.getByRole('button', { name: 'Preview all adjustments' }).click()
  const all = page.getByRole('region', { name: '2 differences' })
  await expect(all).toContainText('QAHA')
  await expect(all.locator('time[datetime="2026-06-30"]').first()).toBeVisible()
  await expectNoOverflow(page)
  await all.getByRole('button', { name: 'Confirm 2 adjustments' }).click()
  await expect(page.getByText('2 adjustments recorded. The ledger has been updated.')).toBeVisible()

  await page.goto(`/accounts/${accounts.data[0].id}/holdings`)
  await expect(page.getByText('QAHA', { exact: true }).first()).toBeVisible()
  await expect(page.getByText(/12\.5/).filter({ visible: true }).first()).toBeVisible()

  // A later file no longer lists QAHB. It is sold only because the owner says so.
  await page.goto('/accounts')
  await preview(page, 'Symbol,Quantity,As Of\nQAHA,12.5,2026-07-31\n')
  const left = page.getByRole('region', { name: 'Holdings not in this file' })
  await expect(left).toContainText('QAHB (3)')
  await expectNoOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('left-out.png') })
  await left.getByRole('checkbox').click()
  await expect(left.getByRole('checkbox')).toBeChecked()
  await page.getByRole('button', { name: 'Save holdings' }).click()
  await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()
  await page.goto(`/accounts/${accounts.data[0].id}/reconciliation`)
  await expect(page.getByRole('heading', { name: 'QAHB difference' })).toBeVisible()
  await page.getByRole('button', { name: 'Preview adjustment' }).click()
  await page.getByRole('button', { name: 'Confirm adjustment' }).click()
  await expect(page.getByText('Adjustment recorded. The ledger has been updated.')).toBeVisible()
  await page.goto(`/accounts/${accounts.data[0].id}/holdings`)
  await expect(page.getByText('QAHA', { exact: true }).first()).toBeVisible()
  await expect(page.getByText('QAHB', { exact: true })).toHaveCount(0)

  // One import goes into one account.
  await page.goto('/accounts')
  await preview(page, 'Individual ...123\nSymbol,Quantity\nQAHA,1\n\nRoth IRA ...456\nSymbol,Quantity\nQAHA,1\n')
  await expect(page.getByText(/Export one account at a time/)).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('several.png') })
})

async function preview(page: Page, file: string) {
  await accountAction(page, 'Import transactions')
  await page.locator('input[type=file]').setInputFiles({ name: 'positions.csv', mimeType: 'text/csv', buffer: Buffer.from(file) })
  await page.getByRole('button', { name: 'Preview', exact: true }).click()
}

async function signin(email: string, password: string) {
  const res = await fetch(`${acceptanceAPIURL()}/auth/signin`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ email, password }),
  })
  if (!res.ok) throw new Error(`signin ${res.status}`)
  return res.headers.get('set-cookie')!.split(';')[0]
}

async function post(cookie: string, path: string, body: unknown) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, {
    method: 'POST', headers: { 'content-type': 'application/json', cookie }, body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`${path} ${res.status} ${await res.text()}`)
}

async function expectNoOverflow(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth + 1)
  expect(wide, 'no horizontal overflow').toBe(false)
}
