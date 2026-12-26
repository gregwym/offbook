import { expect, test, type Locator } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// The user is reading Spending, far down the page, and changes the period from
// there: its button and days stay at the top of the screen, and the card stays
// where it was. They leave with the last card that follows the period, so they
// never stand over Today. Throwaway user; desktop and mobile.

test('the period can be changed from the card being read', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const phone = testInfo.project.name === 'mobile-chromium'
  const user = await createThrowawayUser({ suite: `pinned-period-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const cats = (await call(cookie, 'GET', '/categories')).data as { id: number; slug: string }[]
  const [travel, groceries] = ['travel', 'groceries'].map((slug) => cats.find((c) => c.slug === slug)!.id)
  const account = (await call(cookie, 'POST', '/accounts', {
    name: 'Pinned Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })).data.id as number
  const now = new Date()
  const spend = (back: number, day: number, amount: string, category_id: number) => call(cookie, 'POST', '/transactions', {
    account_id: account, amount: `-${amount}`, description: `Shop ${back}-${day}`, source: 'csv', category_id,
    transaction_date: new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - back, day)).toISOString().slice(0, 10),
  })
  // Last month says what stands out above the cards and is compared with the
  // month before it, a year is not, so everything below them would move.
  await spend(2, 1, '600.00', travel)
  await spend(1, 3, '200.00', travel)
  await spend(1, 12, '450.00', groceries)
  await call(cookie, 'POST', '/budgets', { category_id: groceries, period: 'monthly', amount: '400.00' })

  await signIn(page, user.email, user.password)
  await page.goto('/insights?period=last-month')
  const header = page.locator('header').filter({ has: page.getByRole('heading', { name: 'Insights', level: 1 }) })
  const picker = header.getByRole('button', { name: /^Analysis period: / })
  const lines = page.getByRole('region', { name: 'What stands out' })
  const spending = page.getByRole('region', { name: 'Spending', exact: true })
  const list = page.getByRole('dialog', { name: 'Analysis period' })
  const box = async (of: Locator) => (await of.boundingBox())!
  const scrollTo = (of: Locator, y: number) => of.evaluate((el, y) => window.scrollBy(0, el.getBoundingClientRect().top - y), y)
  await expect(lines).toBeVisible()
  await expect(spending).toContainText('$650.00')

  if (phone) {
    // As in the installed app, where the page reaches behind the status bar.
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('Emulation.setSafeAreaInsetsOverride', { insets: { top: 47, bottom: 34 } })
  }
  await scrollTo(spending, 130)
  await expect.poll(async () => (await box(header)).y).toBe(phone ? 47 : 0)
  const at = (await box(spending)).y
  await page.screenshot({ path: testInfo.outputPath('spending.png') })

  await test.step('two taps for another period, from where the user is', async () => {
    await picker.click()
    await list.getByRole('button', { name: '1Y', exact: true }).click()
    await expect(lines).toHaveCount(0)
    await expect(spending).toContainText('$1,250.00')
    await expect(picker).toBeFocused()
    expect(Math.abs((await box(spending)).y - at), 'Spending stays where it was').toBeLessThanOrEqual(2)
    await choosePeriod(page, 'Last month')
    await expect(lines).toHaveCount(1)
    expect(Math.abs((await box(spending)).y - at), 'and with a card more above it').toBeLessThanOrEqual(2)
  })

  await test.step('closing the list changes nothing', async () => {
    await picker.click()
    // Nothing of the page lies over the list, the phone's navigation included.
    await expect.poll(() => list.evaluate((el) => {
      const { left, width, bottom } = el.getBoundingClientRect()
      return el.contains(document.elementFromPoint(left + width / 2, bottom - 4))
    })).toBe(true)
    await page.keyboard.press('Escape')
    await expect(list).toHaveCount(0)
    await expect(picker).toBeFocused()
    await expect(page).toHaveURL(/\?period=last-month$/)
    expect((await box(spending)).y).toBeCloseTo(at, 0)
  })

  await test.step('days across two years are written in full', async () => {
    await picker.click()
    await list.getByRole('button', { name: 'Custom', exact: true }).click()
    const custom = page.getByRole('dialog', { name: 'Custom period' })
    await custom.getByLabel('From').fill('2025-12-18')
    await custom.getByLabel('To').fill('2026-02-14')
    await custom.getByRole('button', { name: 'Apply' }).click()
    await expect(header).toContainText('Dec 18, 2025 – Feb 14, 2026')
    const size = page.viewportSize()!
    await page.setViewportSize({ width: 320, height: 640 })
    await expect(header).toContainText('Dec 18, 2025 – Feb 14, 2026')
    await expectNoClipping(page, 'custom days on a narrow phone')
    await page.setViewportSize(size)
  })

  await test.step('the result of a price refresh does not stay in the header', async () => {
    await page.route('**/dashboard/allocation*', (route) => route.fulfill({ json: { data: [{ kind: 'equity', value: '100', complete: true }], total: 1 } }))
    await page.route('**/prices/refresh', (route) => route.fulfill({ json: {
      data: { refreshed: 2, historical: 15, history_incomplete: true, skipped: ['ONE', 'TWO', 'THREE'] },
    } }))
    await page.goto('/insights?period=last-month')
    await expect(spending).toContainText('$650.00')
    await scrollTo(spending, 130)
    const { height } = await box(header)
    await header.getByRole('button', { name: 'Refresh prices' }).click()
    const result = page.getByRole('status').filter({ hasText: '15 historical prices added' })
    await expect(result).toBeInViewport({ ratio: 1 })
    await expect.poll(async () => (await box(header)).height).toBe(height)
    await page.screenshot({ path: testInfo.outputPath('refreshed.png') })
    await result.getByRole('button', { name: 'Dismiss' }).click()
    await expect(result).toHaveCount(0)
  })

  await test.step('it leaves with the cards that follow it', async () => {
    // Low enough for the short Today of this small book to fill the screen.
    await page.setViewportSize({ width: page.viewportSize()!.width, height: 480 })
    await scrollTo(page.getByRole('heading', { name: 'Today' }), 20)
    await expect(page.getByRole('heading', { name: 'Today' })).toBeInViewport()
    await expect(picker).not.toBeInViewport()
    await page.screenshot({ path: testInfo.outputPath('today.png') })
  })
})
