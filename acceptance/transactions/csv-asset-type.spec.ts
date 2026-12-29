import { expect, test, type Page } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectInViewport, expectNoOverflow } from '../fixtures/layout.mjs'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { createThrowawayUser, post, signin } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { readAgain } from '../fixtures/importFile.mjs'
import { withoutAI } from '../fixtures/statementAI.mjs'

// A CSV trade whose symbol Offbook does not know yet stays visible in the
// preview. The owner chooses its asset type once, then saves both trades and
// importing the same file again adds nothing. Runs on desktop and a narrow
// mobile viewport.

withoutAI(test)

test('a new trade symbol asks for its asset type once and saves both trades', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `asset-kind-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const symbol = `QM${Date.now().toString(36).toUpperCase()}`
  const account = await post(cookie, '/accounts', {
    name: 'Type Checking', institution_slug: 'manual', account_type: 'investment', currency: 'USD',
  })
  const csv = [
    'Date,Description,Amount,Activity,Symbol,Quantity',
    `2026-12-15,Buy Example,-81.00,Buy,${symbol},2`,
    `2026-12-17,Sell Example,43.00,Sell,${symbol},-1`,
  ].join('\n')

  await signIn(page, user.email, user.password)
  await page.goto('/accounts')
  await openImport(page, 'Type Checking')
  await chooseStatement(page, 'activity.csv', csv)
  await page.getByRole('button', { name: 'Preview', exact: true }).click()

  const dialog = page.getByRole('dialog')
  const chooser = dialog.getByRole('region', { name: 'Asset type for new symbols' })
  await expect(chooser).toBeVisible()
  await expect(chooser).toContainText(symbol)
  const select = chooser.getByLabel(`Asset type for ${symbol}`)
  await expect(select).toHaveValue('')
  await expect(dialog.getByText('2 new', { exact: true })).toBeVisible()
  const buyRow = dialog.locator('tbody tr').filter({ hasText: 'Buy Example' })
  const sellRow = dialog.locator('tbody tr').filter({ hasText: 'Sell Example' })
  await expect(buyRow).toContainText('2 ' + symbol)
  await expect(buyRow).toContainText('-81 USD')
  await expect(sellRow).toContainText('-1 ' + symbol)
  await expect(sellRow).toContainText('43 USD')
  const save = dialog.getByRole('button', { name: 'Import 2 new' })
  await expect(save).toBeDisabled()
  await expectInViewport(page, select)
  await expectNoOverflow(page)
  await testInfo.attach(`${testInfo.project.name}-asset-type-needed`, {
    body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
  })

  // Choosing a fund re-previews with the same rows without calling AI again.
  await select.selectOption('fund')
  await expect(select).toHaveValue('fund')
  await expect(save).toBeEnabled()
  await expect(dialog.getByText('2 new', { exact: true })).toBeVisible()
  await expect(buyRow).toContainText('2 ' + symbol)
  await expect(buyRow).toContainText('-81 USD')
  await expectNoOverflow(page)
  await testInfo.attach(`${testInfo.project.name}-asset-type-chosen`, {
    body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
  })

  await save.click()
  await expect(dialog).toBeHidden()
  const txns = await (await fetch(`${acceptanceAPIURL()}/transactions?account_id=${account.data.id}&limit=50`, { headers: { cookie } })).json()
  expect(txns.data).toHaveLength(4)
  const funds = await (await fetch(`${acceptanceAPIURL()}/assets?kind=fund`, { headers: { cookie } })).json()
  expect(funds.data.some((asset: { symbol: string }) => asset.symbol === symbol)).toBe(true)
  const stocks = await (await fetch(`${acceptanceAPIURL()}/assets?kind=equity`, { headers: { cookie } })).json()
  expect(stocks.data.some((asset: { symbol: string }) => asset.symbol === symbol)).toBe(false)

  // The same file now finds the asset by symbol and books nothing twice.
  await openImport(page, 'Type Checking')
  await chooseStatement(page, 'activity.csv', csv)
  await page.getByRole('button', { name: 'Preview', exact: true }).click()
  await readAgain(page)
  await expect(dialog.getByText('2 in your ledger already', { exact: true })).toBeVisible()
  await expect(dialog.getByRole('region', { name: 'Asset type for new symbols' })).toHaveCount(0)
  await expect(dialog.getByRole('button', { name: 'Import 0 new' })).toBeDisabled()
  await expectNoOverflow(page)
})

async function openImport(page: Page, account: string) {
  await accountAction(page, 'Import transactions', account)
  await page.locator('select').first().selectOption({ label: account })
}

async function chooseStatement(page: Page, name: string, body: string) {
  await page.locator('input[type=file]').setInputFiles({ name, mimeType: 'text/csv', buffer: Buffer.from(body) })
}
