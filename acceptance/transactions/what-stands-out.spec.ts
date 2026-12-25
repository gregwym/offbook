import { expect, test, type Locator } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { randomBytes } from 'node:crypto'
import { call, createThrowawayUser, signin, withQAClient } from '../fixtures/state.mjs'

// The user reads what stands out in the period and follows each line down to
// the transactions and back (#1098). A period without anything unusual says
// nothing. On a phone the first screen still holds net worth and cash flow, also
// with a bank that needs a new sign-in and on a short phone. Throwaway user; desktop and mobile.

test('each line of the summary leads to what is behind it, and back', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `stands-out-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const cats = (await call(cookie, 'GET', '/categories')).data as { id: number; slug: string; name: string }[]
  const [travel, groceries] = ['travel', 'groceries'].map((slug) => cats.find((c) => c.slug === slug)!)
  const account = (await call(cookie, 'POST', '/accounts', {
    name: 'Stands Out Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })).data.id as number
  const now = new Date()
  const spend = (back: number, day: number, amount: string, category: { id: number }) => call(cookie, 'POST', '/transactions', {
    account_id: account, amount: `-${amount}`, description: `Shop ${back}-${day}`, merchant_name: `Way Shop ${'ABC'[back]}${day}`, source: 'csv', category_id: category.id,
    transaction_date: new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - back, day)).toISOString().slice(0, 10),
  })
  // Two months ago 600 + 100, last month 200 + 450: 50 less in all.
  await spend(2, 1, '600.00', travel)
  await spend(2, 5, '100.00', groceries)
  await spend(1, 3, '120.00', travel)
  await spend(1, 9, '80.00', travel)
  await spend(1, 12, '450.00', groceries)
  await call(cookie, 'POST', '/budgets', { category_id: groceries.id, period: 'monthly', amount: '400.00' })
  const bank = `qa-stands-out-${randomBytes(6).toString('hex')}`
  await withQAClient(async (client) => {
    await client.query(
      `INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc, institution_name, status, last_sync_status, last_synced_at)
       VALUES ($1, $2, '\\x00'::bytea, 'QA Reauth Bank', 'active', 'reauth_required', NOW() - INTERVAL '2 days')`,
      [user.id, bank],
    )
    await client.query('UPDATE accounts SET plaid_item_id = $1 WHERE id = $2', [bank, account])
  })

  await signIn(page, user.email, user.password)
  const main = page.getByRole('main')
  const lines = page.getByRole('region', { name: 'What stands out' })
  const banner = page.getByRole('region', { name: 'Spending drill-down' })
  await page.goto('/insights')
  await choosePeriod(page, 'Last month')
  await expect(lines.getByRole('listitem')).toHaveCount(2)
  await expectNoClipping(page, 'insights with a summary')
  if (testInfo.project.name === 'mobile-chromium') {
    await expect(page.getByRole('status').filter({ hasText: 'QA Reauth Bank' })).toBeVisible()
    const spent = await page.getByRole('region', { name: 'Cash flow', exact: true }).getByText('$650.00', { exact: true }).boundingBox()
    const bar = await page.getByRole('navigation').filter({ visible: true }).boundingBox()
    expect(spent!.y + spent!.height, 'cash flow is above the bottom bar').toBeLessThanOrEqual(bar!.y)
    // The smallest phones show both figures first, then what stands out.
    const size = page.viewportSize()!
    await page.setViewportSize({ width: 375, height: 667 })
    const bottom = async (box: Locator) => { const b = await box.boundingBox(); return b!.y + b!.height }
    const net = page.getByRole('region', { name: 'Cash flow', exact: true }).getByText('−$650.00', { exact: true })
    await expect.poll(async () => await bottom(net) <= (await page.getByRole('navigation').filter({ visible: true }).boundingBox())!.y, 'net cash flow on a short phone').toBe(true)
    await expect(page.getByRole('region', { name: 'Net worth', exact: true })).toBeInViewport()
    expect(await bottom(net)).toBeLessThan((await lines.boundingBox())!.y)
    await testInfo.attach('short-phone', { body: await page.screenshot(), contentType: 'image/png' })
    await page.setViewportSize(size)
  }
  await testInfo.attach(`${testInfo.project.name}-what-stands-out`, { body: await page.screenshot(), contentType: 'image/png' })

  await test.step('less spent, down to the transactions', async () => {
    await lines.getByRole('button', { name: /\$50\.00 less spent/ }).click()
    const compare = page.getByRole('dialog', { name: travel.name })
    await expect(compare).toContainText('−$400.00')
    await expect(compare).toContainText('+$350.00')
    await compare.getByRole('link', { name: 'View transactions' }).click()
    await expect(banner.getByTestId('spend-total')).toContainText('200.00')
    await expect(main.getByText('Way Shop B9')).toBeVisible()
    await main.getByRole('link', { name: 'Back to Insights' }).click()
    await expect(compare).toBeVisible()
    await expect(page).toHaveURL(/period=last-month/)
    // The month it is compared with has its own transactions.
    await compare.getByRole('link', { name: /^Transactions of/ }).last().click()
    await expect(banner.getByTestId('spend-total')).toContainText('600.00')
    await main.getByRole('link', { name: 'Back to Insights' }).click()
    await expect(compare).toBeVisible()
    await compare.getByRole('button', { name: 'Close' }).click()
  })

  await test.step('over its budget, down to the transactions', async () => {
    await lines.getByRole('link', { name: `${groceries.name} is $50.00 over` }).click()
    const drawer = page.getByRole('dialog', { name: `${groceries.name} budget` })
    await expect(drawer).toContainText('$450.00')
    await drawer.getByRole('button', { name: /budget transactions/ }).click()
    await expect(banner.getByTestId('spend-total')).toContainText('450.00')
    await main.getByRole('link', { name: 'Back to Budgets' }).click()
    await expect(drawer).toBeVisible()
    await drawer.getByRole('button', { name: 'Close' }).click()
    await main.getByRole('link', { name: 'Back to Insights' }).click()
    await expect(lines).toBeVisible()
    await expect(page).toHaveURL(/period=last-month/)
  })

  // Nothing to compare with that far back, and no budget covers a year.
  await choosePeriod(page, '1Y')
  await expect(page.getByRole('region', { name: 'Net worth', exact: true })).toBeVisible()
  await expect(lines).toHaveCount(0)
})
