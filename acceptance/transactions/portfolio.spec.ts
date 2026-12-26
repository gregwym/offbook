import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { createThrowawayUser, post, savePrice, signin } from '../fixtures/state.mjs'

test('one portfolio combines two accounts and separates money paid in from gain', async ({ page }, info) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: 'portfolio-' + info.project.name })
  const cookie = await signin(user.email, user.password)
  const ago = (days: number) => new Date(Date.now() - days * 86400000).toISOString().slice(0, 10)
  const symbol = 'QAPORT'
  const asset = (await post(cookie, '/assets/ensure', { symbol, kind: 'equity', display_name: 'Total Market' })).data.id
  const ids: number[] = []
  for (const [name, units] of [['Brokerage', '280'], ['Retirement', '80']] as const) {
    const id = (await post(cookie, '/accounts', { name, institution_slug: 'manual', account_type: 'investment', currency: 'USD' })).data.id
    ids.push(id)
    await post(cookie, '/transactions', { account_id: id, amount: String(Number(units) * 100), transaction_date: ago(80), description: 'Deposit', source: 'csv' })
    await post(cookie, `/accounts/${id}/trades`, { kind: 'buy', asset_id: asset, quantity: units, price: '100', trade_date: ago(75) })
  }
  for (const [days, price] of [[75,'100'], [50,'108'], [30,'104'], [12,'115'], [1,'120']] as const) {
    await savePrice({ symbol, kind: 'equity', price, asOf: ago(days) })
  }
  await signIn(page, user.email, user.password)
  await page.goto('/investments?period=custom&from=' + ago(100) + '&to=' + ago(90))
  await expect(page.getByText(/Investment history for this selection/)).toContainText(ago(80))
  await page.getByRole('button', { name: 'See coverage' }).click()
  const coverage = page.getByRole('dialog')
  await expect(coverage.getByText('Records from ' + ago(80))).toHaveCount(2)
  await expectNoClipping(page, 'coverage before the first record')
  await page.goto('/insights')
  await page.getByRole('link', { name: 'Investments', exact: true }).click()
  const card = page.getByRole('region', { name: 'Portfolio value' })
  await expect(card).toContainText('$43,200')
  await expect(card).toContainText('$36,000')
  await expect(card).toContainText('$7,200')
  await expectNoClipping(page)
  await page.screenshot({ path: info.outputPath('overview.png'), fullPage: true })
  const holdings = page.getByRole('region', { name: 'Holdings' })
  await holdings.getByRole('button', { name: /QAPORT/ }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('360 shares')
  await expect(dialog).toContainText('280 shares')
  await expect(dialog).toContainText('80 shares')
  await expect(dialog.getByRole('button', { name: /Buy/ }).first()).toBeVisible()
  await expectNoClipping(page)
  await page.screenshot({ path: info.outputPath('holding.png') })
  await dialog.getByRole('button', { name: /Buy/ }).first().click()
  await expect(dialog.getByRole('link', { name: 'Original transaction' })).toBeVisible()
  await page.goBack()
  await expect(dialog).toContainText('360 shares')
  await page.goBack()
  await page.getByLabel('Investment account').selectOption(String(ids[1]))
  await expect(card).toContainText('$9,600')
  await expect(card).toContainText('$1,600')
  await page.goto('/accounts/' + ids[0] + '/holdings')
  await page.getByRole('link', { name: 'View performance in Investments' }).click()
  await expect(card).toContainText('$33,600')
  await page.getByRole('link', { name: 'Back to Holdings' }).click()
  await expect(page).toHaveURL(new RegExp('/accounts/' + ids[0] + '/holdings$'))
  await page.goto('/accounts/' + ids[0] + '/holdings/' + asset)
  await page.getByRole('link', { name: 'View QAPORT across accounts' }).click()
  await expect(dialog).toContainText('360 shares')
  await dialog.getByRole('link', { name: /Retirement/ }).click()
  await expect(page).toHaveURL(new RegExp('/accounts/' + ids[1] + '/holdings/' + asset + '$'))
  await page.getByRole('link', { name: 'Back to Investments' }).click()
  await expect(dialog).toContainText('360 shares')

  await page.goto('/accounts/' + ids[1])
  await page.getByRole('button', { name: 'Open Buy QAPORT' }).click()
  await dialog.getByRole('link', { name: 'View QAPORT in Investments' }).click()
  await expect(dialog).toContainText('360 shares')
  await page.goBack()
  await expect(dialog).toContainText('Buy QAPORT')
  await expectNoClipping(page, 'trade')

  await page.goto('/insights?period=custom&from=' + ago(24) + '&to=' + ago(1) + '&detail=net-worth&day=' + ago(4))
  await dialog.getByRole('link', { name: 'View Investments' }).click()
  await expect(page).toHaveURL(new RegExp('pin=' + ago(4)))
  await expect(card).toBeVisible()
  await page.getByRole('link', { name: 'Back to Insights' }).click()
  await expect(dialog.getByRole('slider')).toHaveAttribute('aria-valuetext', /41,400/)
  await expect(page).toHaveURL(new RegExp('day=' + ago(4)))
  await dialog.getByRole('link', { name: 'View Investments' }).click()
  await expect(card).toBeVisible()
  await page.setViewportSize({ width: 820, height: 1024 })
  await expectNoClipping(page)
})
