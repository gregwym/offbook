import { randomBytes } from 'node:crypto'
import { expect, test, type Locator, type Page } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, signin, withQAClient } from '../fixtures/state.mjs'

// A visit that crosses the parts of #1098: the user puts the bank notice away,
// follows a category of six months to its transactions, comes back to the same
// row and opens the household, which shows only what is shared with it.
// Throwaway household; desktop and mobile.

const BANK = 'Context Bank'
const top = (box: Locator) => box.evaluate((el) => el.scrollTop)
const loaded = (page: Page) => expect(page.getByText('Loading…')).toHaveCount(0)

test('the days, the row and a closed notice survive the way back, and the household sees its own', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const householdID = await withQAClient(async (client) => Number((await client.query(
    "INSERT INTO households (name, created_at, updated_at) VALUES ('Context Household', NOW(), NOW()) RETURNING id",
  )).rows[0].id))
  const user = await createThrowawayUser({ suite: `context-${testInfo.project.name}`, householdID, role: 'owner' })
  const cookie = await signin(user.email, user.password)
  const kinds = ((await call(cookie, 'GET', '/categories')).data as { id: number; slug: string; name: string; is_system: boolean; parent_id?: number }[])
    .filter((c) => c.is_system && !c.parent_id && !['income', 'transfer', 'investments', 'reconciliation'].includes(c.slug))
    .slice(0, 18)
  const account = async (name: string) => (await call(cookie, 'POST', '/accounts', {
    name, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })).data.id as number
  const [shared, own] = [await account('Context shared'), await account('Context own')]
  const now = new Date()
  const day = (months: number, date: number) => new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - months, date)).toISOString().slice(0, 10)
  const spend = (account_id: number, amount: string, date: string, category_id: number) =>
    call(cookie, 'POST', '/transactions', { account_id, amount: `-${amount}`, description: 'Context shop', transaction_date: date, source: 'csv', category_id })
  // Six months have six months before them to compare with.
  await spend(own, '1.00', day(14, 5), kinds[0].id)
  for (const [i, kind] of kinds.entries()) await spend(own, `${700 + i * 10}.00`, day(2, i + 1), kind.id)
  await spend(shared, '41.00', day(2, 20), kinds[0].id)
  await call(cookie, 'PUT', `/accounts/${shared}/shares`, { household_id: householdID, visibility: 'balance_and_txns' })
  await withQAClient(async (client) => {
    const item = `qa-context-${randomBytes(6).toString('hex')}`
    await client.query(
      `INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc, institution_name, status, last_sync_status, last_synced_at)
       VALUES ($1, $2, '\\x00'::bytea, $3, 'active', 'reauth_required', NOW() - INTERVAL '2 days')`,
      [user.id, item, BANK],
    )
    await client.query('UPDATE accounts SET plaid_item_id = $1 WHERE id = $2', [item, own])
  })

  await signIn(page, user.email, user.password)
  await page.goto('/insights')
  const main = page.getByRole('main')
  const notice = page.getByRole('status').filter({ hasText: BANK })
  await notice.getByRole('button', { name: 'Close' }).click()
  await expect(notice).toHaveCount(0)

  await choosePeriod(page, '6M')
  const card = page.getByRole('region', { name: 'Spending', exact: true })
  await card.getByRole('button', { name: 'Trend', exact: true }).click()
  await card.getByRole('button', { name: 'Spending details' }).click()
  const sheet = page.getByRole('dialog', { name: 'Spending' })
  const row = sheet.getByRole('listitem').last()
  const link = row.getByRole('link', { name: / transactions$/ })
  await link.scrollIntoViewIfNeeded()
  const [left, text, target] = [await top(sheet), await row.innerText(), new URL(await link.getAttribute('href') ?? '', page.url())]
  expect(left).toBeGreaterThan(100)
  await link.click()
  await expect(page.getByRole('region', { name: 'Spending drill-down' }).getByTestId('spend-total')).toContainText(text.match(/[\d,]+\.\d\d/)![0])
  for (const part of ['from', 'to', 'category_id']) expect(new URL(page.url()).searchParams.get(part), part).toBe(target.searchParams.get(part))
  await expect(notice).toHaveCount(0)

  await main.getByRole('link', { name: 'Back to Insights' }).click()
  await expect(row).toBeInViewport()
  await expect.poll(async () => Math.abs(await top(sheet) - left)).toBeLessThanOrEqual(2)
  expect(await row.innerText()).toBe(text)
  await expect(sheet.getByRole('button', { name: 'Trend', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(sheet.getByRole('button', { name: 'Analysis period: 6M' })).toBeVisible()
  await loaded(page)
  await expect(notice).toHaveCount(0)
  await sheet.getByRole('button', { name: 'Close' }).click()

  await page.getByRole('button', { name: 'Switch book · Personal' }).filter({ visible: true }).click()
  await page.getByRole('menuitemradio', { name: 'Household' }).click()
  await expect(page).toHaveURL(/\/h\/insights/)
  await choosePeriod(page, '6M')
  await loaded(page)
  await card.getByRole('button', { name: 'Categories', exact: true }).click()
  await card.getByRole('button', { name: 'Spending details' }).click()
  await expect(sheet.getByRole('listitem')).toHaveCount(1)
  await expect(sheet.getByRole('listitem')).toContainText('$41.00')
  // The only link is the Reports entry; no row opens a member's transactions.
  await expect(sheet.getByRole('link')).toHaveCount(1)
  await expect(sheet.getByRole('link', { name: 'Reports' })).toHaveAttribute(
    'href', '/h/reports?period=6m&tab=spending&group_by=category&book=household',
  )
  await expect(page.locator('body')).not.toContainText('Context own')
  await expect(notice).toHaveCount(0)
})
