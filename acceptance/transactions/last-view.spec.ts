import { expect, test, type Page } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { navigateMain } from '../fixtures/nav.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, signin, withQAClient } from '../fixtures/state.mjs'

// Pages open the way they were left, with what they showed, and are brought up
// to date in place (#1336). Changes come from this screen, another device and
// another member. Throwaway household; desktop and mobile.

const comeBack = (page: Page) => page.evaluate(() => {
  window.dispatchEvent(new Event('blur'))
  window.dispatchEvent(new Event('focus'))
})

// watchLoading reports whether a loading state was ever on the page.
const watchLoading = (page: Page) => page.evaluate(() => {
  const seen = { loading: false }
  new MutationObserver(() => { seen.loading ||= document.querySelector('main')?.textContent?.includes('Loading…') ?? false })
    .observe(document.body, { childList: true, subtree: true, characterData: true })
  Object.assign(window, { seen })
})
const sawLoading = (page: Page) => page.evaluate(() => (window as unknown as { seen: { loading: boolean } }).seen.loading)

test('pages keep their last view and figures, and catch up with every change', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const householdID = await withQAClient(async (client) => Number((await client.query(
    "INSERT INTO households (name, created_at, updated_at) VALUES ('Last View Household', NOW(), NOW()) RETURNING id",
  )).rows[0].id))
  const partner = await createThrowawayUser({ suite: `last-view-partner-${testInfo.project.name}`, householdID, role: 'owner' })
  const user = await createThrowawayUser({ suite: `last-view-${testInfo.project.name}`, householdID })
  const [theirs, mine] = [await signin(partner.email, partner.password), await signin(user.email, user.password)]
  const cats = (await call(mine, 'GET', '/categories')).data as { id: number; slug: string; name: string }[]
  const [groceries, travel] = ['groceries', 'travel'].map((slug) => cats.find((c) => c.slug === slug)!)
  const account = async (owner: typeof mine, name: string) => (await call(owner, 'POST', '/accounts', {
    name, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })).data.id as number
  const now = new Date()
  const lastMonth = (day: number) => new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, day)).toISOString().slice(0, 10)
  const spend = (owner: typeof mine, account_id: number, amount: string, description: string, category_id: number) =>
    call(owner, 'POST', '/transactions', { account_id, amount: `-${amount}`, description, transaction_date: lastMonth(10), source: 'csv', category_id })
  const own = await account(mine, 'View Checking')
  const joint = await account(theirs, 'Joint Checking')
  const holiday = await account(theirs, 'Holiday Savings')
  await spend(mine, own, '60.00', 'View Market', groceries.id)
  await spend(mine, own, '25.00', 'View Corner', groceries.id)
  await spend(theirs, joint, '300.00', 'Joint Market', groceries.id)
  await spend(theirs, holiday, '77.00', 'Holiday Hotel', travel.id)
  for (const id of [joint, holiday]) await call(theirs, 'PUT', `/accounts/${id}/shares`, { household_id: householdID, visibility: 'full_read' })

  await signIn(page, user.email, user.password)
  const main = page.getByRole('main')
  const nav = (name: string) => navigateMain(page, name)
  const spending = main.getByRole('region', { name: 'Spending', exact: true })
  const shot = (name: string) => page.screenshot({ path: testInfo.outputPath(`${name}.png`) })

  await test.step('Insights, Reports, Investments and Transactions share one time', async () => {
    await page.goto('/insights')
    await choosePeriod(page, 'Last month')
    await expect(spending).toContainText('$85.00')
    await nav('Reports')
    await expect(page.getByRole('button', { name: 'Report period: Last month' })).toBeVisible()
    await expect(main).toContainText('$85.00')
    await shot('reports')
    await nav('Investments')
    await expect(main.getByRole('heading', { name: 'Investments', level: 1 })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Investment period: Last month' })).toBeVisible()
    await nav('Transactions')
    await expect(page.getByRole('button', { name: 'Transaction period: Last month' })).toBeVisible()
    await expect(main.getByText('View Market').filter({ visible: true }).first()).toBeVisible()
    await shot('transactions')
  })

  await test.step('a page shows its last figures while the new ones are on their way', async () => {
    // Another device files something; this one only hears of it slowly.
    await spend(mine, own, '15.00', 'View Kiosk', groceries.id)
    await page.route('**/api/v1/**', async (route) => {
      await new Promise((done) => setTimeout(done, 400))
      await route.continue()
    })
    await watchLoading(page)
    await nav('Insights')
    await expect(spending).toContainText('$85.00')
    await expect(spending).toContainText('$100.00')
    expect(await sawLoading(page), 'no loading state on the way').toBe(false)
    await page.unroute('**/api/v1/**')
  })

  await test.step('back on this page, a change from another device shows by itself', async () => {
    await spend(mine, own, '10.00', 'View Stand', groceries.id)
    await comeBack(page)
    await expect(spending).toContainText('$110.00')
  })

  await test.step('a changed category moves the figures of every page', async () => {
    const rows = (await call(mine, 'GET', '/transactions?search=View%20Market')).data as { id: number }[]
    await page.goto(`/transactions?transaction=${rows[0].id}`)
    await page.getByRole('button', { name: 'Category for View Market', exact: true }).filter({ visible: true }).first().click()
    await Promise.all([
      page.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().includes(`/transactions/${rows[0].id}`)),
      page.getByRole('option', { name: travel.name, exact: true }).click(),
    ])
    if (await page.getByRole('dialog').count()) await page.keyboard.press('Escape')
    await nav('Insights')
    await expect(spending.getByRole('listitem').filter({ hasText: travel.name })).toContainText('$60.00')
    await expect(spending.getByRole('listitem').filter({ hasText: groceries.name })).toContainText('$50.00')
    await nav('Reports')
    await expect(main).toContainText('$60.00')
  })

  await test.step('nothing of an account stays once its owner stops sharing it', async () => {
    await page.getByRole('group', { name: 'Book' }).getByRole('button', { name: 'Household', exact: true }).click()
    await expect(page).toHaveURL(/\/h\/reports/)
    await nav('Insights')
    await choosePeriod(page, 'Last month')
    await expect(spending).toContainText('$377.00')
    await expect(main).toContainText('Holiday Savings')
    await nav('Budgets')
    await expect(main.getByRole('heading', { name: 'Shared budgets' })).toBeVisible()
    await call(theirs, 'PUT', `/accounts/${holiday}/shares`, { household_id: householdID, visibility: 'private' })
    await nav('Insights')
    await expect(spending).toContainText('$300.00')
    await expect(main).not.toContainText('Holiday Savings')
    await expect(main).not.toContainText('77.00')
    await shot('unshared')
  })
})
