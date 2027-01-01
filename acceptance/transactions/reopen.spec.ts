import { expect, test } from '@playwright/test'
import { navigateMain } from '../fixtures/nav.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// Offbook opens with what it showed last, also without a connection, and keeps
// nothing on the device after a sign-out (#1336). Desktop and mobile.

test.use({ serviceWorkers: 'allow' })

const kept = (page: import('@playwright/test').Page) => page.evaluate(() => new Promise<number>((resolve, reject) => {
  const request = indexedDB.open('offbook')
  request.onerror = () => reject(request.error)
  request.onsuccess = () => {
    const count = request.result.transaction('last').objectStore('last').count()
    count.onsuccess = () => { request.result.close(); resolve(count.result) }
  }
}))

test('a reload without a connection shows the last figures, until the user signs out', async ({ page, context }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `reopen-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const cats = (await call(cookie, 'GET', '/categories')).data as { id: number; slug: string }[]
  const account = (await call(cookie, 'POST', '/accounts', {
    name: 'Reopen Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })).data.id as number
  const spend = (amount: string, description: string) => call(cookie, 'POST', '/transactions', {
    account_id: account, amount: `-${amount}`, description, transaction_date: new Date().toISOString().slice(0, 10), source: 'csv',
    category_id: cats.find((c) => c.slug === 'groceries')!.id,
  })
  await spend('64.00', 'Reopen Market')

  const main = page.getByRole('main')
  const spending = main.getByRole('region', { name: 'Spending', exact: true })
  const stale = main.getByText(/It shows what was here/)
  await signIn(page, user.email, user.password)
  await page.goto('/insights?period=1y')
  await expect(spending).toContainText('$64.00')
  await navigateMain(page, 'Transactions')
  await expect(main.getByText('Reopen Market').filter({ visible: true }).first()).toBeVisible()
  await navigateMain(page, 'Insights')
  await expect(page.locator('[data-filling]')).toHaveCount(0)
  // The code of the other pages is kept a little later.
  await expect.poll(() => page.evaluate(async () => (await (await caches.open('offbook-shell')).keys()).filter((r) => r.url.includes('BudgetsPage')).length)).toBeGreaterThan(0)
  await expect.poll(() => kept(page)).toBeGreaterThan(5)

  await test.step('without a connection', async () => {
    await context.setOffline(true)
    await page.reload()
    await expect(spending).toContainText('$64.00')
    await expect(stale).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('offline.png') })
    await navigateMain(page, 'Transactions')
    await expect(main.getByText('Reopen Market').filter({ visible: true }).first()).toBeVisible()
    await expect(stale).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('offline-transactions.png') })
    // Never opened before: there is nothing to show, and it says so.
    await navigateMain(page, 'Budgets')
    await expect(main.getByRole('heading', { name: 'Budgets', level: 1 })).toBeVisible()
  })

  await test.step('with one again, it catches up', async () => {
    await context.setOffline(false)
    await spend('6.00', 'Reopen Kiosk')
    await page.goto('/insights')
    await expect(spending).toContainText('$70.00')
    await expect(stale).toHaveCount(0)
    await expect(page.getByText(/Last updated/)).toHaveCount(0)
  })

  await test.step('after a sign-out nothing is left', async () => {
    await page.getByRole('button', { name: 'Account menu' }).filter({ visible: true }).click()
    await page.getByRole('menuitem', { name: 'Sign out' }).click()
    await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible()
    await expect.poll(() => kept(page)).toBe(0)
    await context.setOffline(true)
    await page.goto('/insights')
    await expect(page.getByRole('heading', { name: 'Can’t reach Offbook' })).toBeVisible()
    await expect(page.getByText('$70.00')).toHaveCount(0)
    await context.setOffline(false)
  })

  await test.step('a sign-out without a connection holds once there is one', async () => {
    await signIn(page, user.email, user.password)
    await page.goto('/insights')
    await expect(spending).toBeVisible()
    await context.setOffline(true)
    await page.getByRole('button', { name: 'Account menu' }).filter({ visible: true }).click()
    await page.getByRole('menuitem', { name: 'Sign out' }).click()
    await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible()
    await context.setOffline(false)
    await page.goto('/insights')
    await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible()
    await expect(spending).toHaveCount(0)
  })
})
