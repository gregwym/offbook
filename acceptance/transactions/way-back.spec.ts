import { expect, test, type Page } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'
import { navigateMain } from '../fixtures/nav.mjs'

// The user opens what is behind a figure and comes back: the days, the open
// view and the place on the page are as they were (#1098). So does a tab, and a
// second tap on it leads to the top (#1336). Throwaway users; desktop and mobile.

const pageTop = (page: Page) => page.evaluate(() => Math.round(window.scrollY))
const near = (a: number) => ({ asymmetricMatch: (b: number) => Math.abs(a - b) <= 2 })

test('going back finds the page as it was left', async ({ page }) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `way-back-${test.info().project.name}` })
  const cookie = await signin(user.email, user.password)
  // Only the built-in ones that count as spending: the instance also holds
  // what other tests created.
  const cats = ((await call(cookie, 'GET', '/categories')).data as { id: number; slug: string; name: string; is_system: boolean; parent_id?: number }[])
    .filter((c) => c.is_system && !c.parent_id && !['income', 'transfer', 'investments', 'fixed-assets', 'reconciliation'].includes(c.slug))
  const groceries = cats.find((c) => c.slug === 'groceries')!
  // Enough of them that the page has to scroll.
  const kinds = cats.slice(0, 18)
  const now = new Date()
  const lastMonth = (day: number) => new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, day)).toISOString().slice(0, 10)
  const accounts: number[] = []
  for (let i = 1; i <= 24; i++) {
    accounts.push((await call(cookie, 'POST', '/accounts', {
      name: `Way ${String(i).padStart(2, '0')}`, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id)
  }
  for (const [i, kind] of kinds.entries()) {
    await call(cookie, 'POST', '/transactions', {
      account_id: accounts[0], amount: `-${100 - i}.00`, description: `Shop ${i}`,
      transaction_date: lastMonth(i + 1), source: 'csv', category_id: kind.id,
    })
  }
  await call(cookie, 'POST', '/budgets', { category_id: groceries.id, period: 'monthly', amount: '500.00' })

  await signIn(page, user.email, user.password)
  const main = page.getByRole('main')
  const nav = (name: string) => navigateMain(page, name)
  const banner = page.getByRole('region', { name: 'Spending drill-down' })
  const search = (words: string) => Promise.all([
    page.waitForResponse((r) => new URL(r.url()).searchParams.get('search') === words),
    main.getByRole('searchbox').fill(words),
  ])

  await test.step('from a card on Insights to the same view in Reports', async () => {
    await page.goto('/insights')
    await choosePeriod(page, 'Last month')
    const card = page.getByRole('region', { name: 'Spending', exact: true })
    await card.getByRole('button', { name: 'Merchants', exact: true }).click()
    await expect(page.locator('[data-filling]')).toHaveCount(0)
    const link = card.getByRole('link', { name: 'Spending report' })
    await page.evaluate(() => window.scrollTo(0, 250))
    const left = await pageTop(page)
    expect(left).toBeGreaterThan(100)
    await link.evaluate((el) => (el as HTMLElement).click())
    await expect(page.getByRole('button', { name: 'Report period: Last month' })).toBeVisible()
    await expect(page.getByLabel('Group by')).toHaveValue('merchant')
    await expect(main).toContainText('Shop')
    expect(await pageTop(page)).toBe(0)
    await main.getByRole('link', { name: 'Back to Insights' }).click()
    await expect(card.getByRole('button', { name: 'Merchants', exact: true })).toHaveAttribute('aria-pressed', 'true')
    await expect(page.getByRole('button', { name: 'Analysis period: Last month' }).first()).toBeVisible()
    await expect.poll(() => pageTop(page)).toEqual(near(left))
    await card.getByRole('button', { name: 'Categories', exact: true }).click()
  })

  await test.step('from a row on Insights, past the tabs of an account', async () => {
    const link = main.getByRole('link', { name: 'Way 24 transactions' })
    await link.scrollIntoViewIfNeeded()
    const left = await pageTop(page)
    expect(left).toBeGreaterThan(300)
    await link.click()
    await expect(main.getByRole('heading', { name: 'Way 24' })).toBeVisible()
    expect(await pageTop(page)).toBe(0)
    await search('rent')
    await main.getByRole('link', { name: 'Reconciliation', exact: true }).click()
    await expect(page).toHaveURL(/\/reconciliation$/)
    // The account's list keeps what it was narrowed to.
    await page.goBack()
    await expect(main.getByRole('searchbox')).toHaveValue('rent')
    await page.goForward()
    await expect(page).toHaveURL(/\/reconciliation$/)
    // The tab that is open already is not another step.
    await main.getByRole('link', { name: 'Reconciliation', exact: true }).click()
    // The cards arrive one by one, the slow net worth last, and each can change
    // how long the page is.
    const slow = [['**/dashboard/summary*', 400], ['**/dashboard/net-worth*', 800]] as const
    for (const [url, ms] of slow) {
      await page.route(url, async (route) => {
        await new Promise((done) => setTimeout(done, ms))
        await route.continue()
      })
    }
    const last = page.waitForResponse('**/dashboard/net-worth*')
    await main.getByRole('link', { name: 'Back to Insights' }).click()
    await expect(page).toHaveURL(/\/insights\?.*period=last-month/)
    await last
    await expect(page.locator('[data-filling]')).toHaveCount(0)
    await expect.poll(() => pageTop(page)).toEqual(near(left))
    for (const [url] of slow) await page.unroute(url)
  })

  await test.step('with the browser, from the plain list to the drill-down before it', async () => {
    await main.getByRole('region', { name: 'Spending', exact: true }).getByRole('link', { name: `${kinds[0].name} transactions`, exact: true }).click()
    await expect(banner.getByTestId('spend-total')).toContainText('100.00')
    const drill = page.url()
    await search('Shop 0')
    // The tab of the open page only leads to its top. Coming from another page
    // it opens the user's own list, without the conditions of this link.
    await nav('Transactions')
    await expect(banner).toBeVisible()
    await nav('Budgets')
    await expect(main.getByRole('heading', { name: 'Budgets', level: 1 })).toBeVisible()
    await nav('Transactions')
    await expect(banner).toBeHidden()
    await expect(main.getByRole('searchbox')).toHaveValue('')
    await page.goBack()
    await page.goBack()
    await expect(banner.getByTestId('spend-total')).toContainText('100.00')
    await expect(banner).toContainText(kinds[0].name)
    await expect(main.getByRole('searchbox')).toHaveValue('Shop 0')
    expect(page.url()).toBe(`${drill}&search=Shop+0`)
    await main.getByRole('link', { name: 'Back to Insights' }).click()
    await expect(page).toHaveURL(/\/insights\?.*period=last-month/)
  })

  await test.step('from the budget of an earlier month', async () => {
    await main.getByRole('link', { name: 'All budgets' }).click()
    await expect(page).toHaveURL(/\/budgets\?month=\d{4}-\d{2}(&|$)/)
    await main.getByRole('button', { name: new RegExp(groceries.name) }).first().click()
    const drawer = page.getByRole('dialog', { name: `${groceries.name} budget` })
    await drawer.getByRole('button', { name: /budget transactions/ }).click()
    await expect(banner).toContainText('1 transaction')
    await main.getByRole('link', { name: 'Back to Budgets' }).click()
    await expect(drawer).toBeVisible()
    await expect(page).toHaveURL(/month=\d{4}-\d{2}/)
    await drawer.getByRole('button', { name: 'Close' }).click()
  })

  await test.step('from the accounts list, and by a tab, whose second tap leads to the top', async () => {
    await nav('Accounts')
    const link = main.getByRole('link', { name: 'Way 01', exact: true })
    await link.scrollIntoViewIfNeeded()
    const left = await pageTop(page)
    expect(left).toBeGreaterThan(300)
    await link.click()
    await expect(main.getByRole('heading', { name: 'Way 01' })).toBeVisible()
    await page.goBack()
    await expect.poll(() => pageTop(page)).toEqual(near(left))
    await nav('Insights')
    await expect(main.getByRole('heading', { name: 'Insights' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Analysis period: Last month' }).first()).toBeVisible()
    await nav('Accounts')
    await expect.poll(() => pageTop(page)).toEqual(near(left))
    await nav('Accounts')
    await expect.poll(() => pageTop(page)).toBe(0)
  })
})

test('the way back shows the next user nothing of the last one', async ({ page }) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const [last, next] = await Promise.all(['last', 'next'].map((name) =>
    createThrowawayUser({ suite: `way-back-${name}-${test.info().project.name}` })))
  const cookie = await signin(last.email, last.password)
  const account = (await call(cookie, 'POST', '/accounts', {
    name: 'Last user', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })).data.id as number
  await call(cookie, 'POST', '/transactions', {
    account_id: account, amount: '-12.00', description: 'Row of the last user', transaction_date: new Date().toISOString().slice(0, 10), source: 'csv',
  })
  const main = page.getByRole('main')
  const row = main.getByText('Row of the last user').filter({ visible: true })
  const nav = (name: string) => navigateMain(page, name)

  await signIn(page, last.email, last.password)
  await nav('Transactions')
  await expect(row.first()).toBeVisible()
  await nav('Insights')
  await expect(main.getByRole('heading', { name: 'Insights' })).toBeVisible()
  await page.getByRole('button', { name: 'Account menu' }).filter({ visible: true }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await page.getByLabel('Email').fill(next.email)
  await page.getByLabel('Password').fill(next.password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(main.getByRole('heading', { name: 'Insights' })).toBeVisible()

  // A list that can't be read must not fall back on what the last user saw.
  await page.route('**/api/v1/transactions?*', (route) => route.fulfill({ status: 500, json: {} }))
  await page.goBack()
  await expect(page).toHaveURL(/\/transactions$/)
  await expect(main.locator('.note-error').first()).toBeVisible()
  await expect(row).toHaveCount(0)
})
