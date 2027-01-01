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
  // Investments remembers the days it was left at (#1336); a link that names
  // its own goes first.
  await page.goto('/investments?period=1y')
  const card = page.getByRole('region', { name: 'Portfolio value' })
  await expect(card).toContainText('$43,200')
  await expect(card).toContainText('$36,000')
  await expect(card).toContainText('$7,200')
  await expectNoClipping(page, 'overview')
  await page.screenshot({ path: info.outputPath('overview.png'), fullPage: true })
  const holdings = page.getByRole('region', { name: 'Holdings' })
  await holdings.getByRole('button', { name: /QAPORT/ }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('360 shares')
  await expect(dialog).toContainText('280 shares')
  await expect(dialog).toContainText('80 shares')
  await expect(dialog.getByRole('button', { name: /Buy/ }).first()).toBeVisible()
  await expectNoClipping(page, 'holding')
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
  await expect(dialog).toContainText('80 shares')
  await dialog.getByRole('button', { name: /Buy/ }).first().click()
  await dialog.getByRole('button', { name: /Back/ }).click()
  await expect(dialog).toContainText('80 shares')
  await dialog.getByRole('button', { name: /Buy/ }).first().click()
  await dialog.getByRole('button', { name: 'Close' }).click()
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
  // The account has only 80 days of history. Keep the closing month from
  // the annual chart even when Investments could show the days separately.
  const month = new Date(ago(40))
  month.setUTCMonth(month.getUTCMonth() + 1, 0)
  const end = month.toISOString().slice(0, 10)
  await page.goto('/insights?period=custom&from=' + ago(360) + '&to=' + ago(1) + '&detail=net-worth&day=' + end)
  const dateLabel = month.toLocaleDateString('en-US', { month: 'long', year: 'numeric', timeZone: 'UTC' })
  await expect(dialog.getByRole('slider')).toHaveAttribute('aria-valuetext', new RegExp(dateLabel))
  await dialog.getByRole('link', { name: 'View Investments' }).click()
  await expect(card.getByRole('slider')).toHaveAttribute('aria-valuetext', new RegExp(dateLabel))
  await page.setViewportSize({ width: 820, height: 1024 })
  await expectNoClipping(page, 'tablet')
})

test('an old sold trade and a day before the shared records both explain themselves', async ({ page }, info) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: 'portfolio-old-' + info.project.name })
  const cookie = await signin(user.email, user.password)
  const ago = (days: number) => new Date(Date.now() - days * 86400000).toISOString().slice(0, 10)
  const open = async (name: string, account_type: string) =>
    (await post(cookie, '/accounts', { name, institution_slug: 'manual', account_type, currency: 'USD' })).data.id as number
  const asset = (await post(cookie, '/assets/ensure', { symbol: 'QAPAST', kind: 'equity', display_name: 'Former Fund' })).data.id
  for (const [days, price] of [[600, '100'], [500, '110']] as const) await savePrice({ symbol: 'QAPAST', kind: 'equity', price, asOf: ago(days) })
  const former = await open('Former broker', 'investment')
  await post(cookie, '/transactions', { account_id: former, amount: '1000', transaction_date: ago(600), description: 'Deposit', source: 'csv' })
  await post(cookie, `/accounts/${former}/trades`, { kind: 'buy', asset_id: asset, quantity: '10', price: '100', trade_date: ago(600) })
  await post(cookie, `/accounts/${former}/trades`, { kind: 'sell', asset_id: asset, quantity: '10', price: '110', trade_date: ago(500) })
  await signIn(page, user.email, user.password)

  await page.goto('/accounts/' + former)
  await page.getByRole('button', { name: 'Open Sell QAPAST' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('link', { name: 'View QAPAST in Investments' }).click()
  await expect(dialog).toContainText('Former Fund')
  await expect(dialog).toContainText('+$100.00')
  await expect(dialog.getByRole('button', { name: /Sell/ }).first()).toBeVisible()
  await expectNoClipping(page, 'sold holding')
  await page.screenshot({ path: info.outputPath('sold.png') })

  // Checking was there long before the only investment records of this person.
  const later = await createThrowawayUser({ suite: 'portfolio-late-' + info.project.name })
  const lateCookie = await signin(later.email, later.password)
  // The broker starts with a month, so the month before ends on the close its gain counts from.
  const opened = new Date(ago(40).slice(0, 8) + '01')
  const eve = new Date(opened.getTime() - 86400000)
  for (const [name, type, on] of [['Checking', 'checking', ago(300)], ['New broker', 'investment', opened.toISOString().slice(0, 10)]] as const) {
    const id = (await post(lateCookie, '/accounts', { name, institution_slug: 'manual', account_type: type, currency: 'USD' })).data.id
    await post(lateCookie, '/transactions', { account_id: id, amount: '5000', transaction_date: on, description: 'Deposit', source: 'csv' })
  }
  await page.context().clearCookies()
  await signIn(page, later.email, later.password)
  const month = new Date(ago(150))
  month.setUTCMonth(month.getUTCMonth() + 1, 0)
  for (const [shot, day] of [['early-day', month], ['eve', eve]] as const) {
    const end = day.toISOString().slice(0, 10)
    await page.goto('/insights?period=custom&from=' + ago(360) + '&to=' + ago(1) + '&detail=net-worth&day=' + end)
    await dialog.getByRole('link', { name: 'View Investments' }).click()
    const card = page.getByRole('region', { name: 'Portfolio value' })
    const named = day.toLocaleDateString('en-US', { month: 'long', year: 'numeric', timeZone: 'UTC' })
    await expect(card.getByRole('status')).toContainText('No comparable value for ' + named)
    await expect(page).toHaveURL(new RegExp('pin=' + end))
    await expectNoClipping(page, 'day before the records')
    await page.screenshot({ path: info.outputPath(shot + '.png') })
    // The left end of the chart is the first day with records, not that day at $0.
    const slider = card.getByRole('slider')
    await slider.press('Home')
    await expect(slider).toHaveAttribute('aria-valuetext', /\$5,000/)
    await expect(slider).not.toHaveAttribute('aria-valuetext', new RegExp(named))
    await page.screenshot({ path: info.outputPath(shot + '-first.png') })
    await page.getByRole('link', { name: 'Back to Insights' }).click()
    await expect(page).toHaveURL(new RegExp('day=' + end))
  }
})
