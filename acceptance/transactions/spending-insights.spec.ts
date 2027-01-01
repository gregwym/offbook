import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'

// Browser regression for the Insights spending band (#456): ordinary spend
// must render as a positive amount with a bar, refunds net against their
// category, and a move between own accounts filed under Transfer must not
// count as spending (#814: the category is the only transfer signal).
// Top merchants (#532) must agree: the refund nets against its merchant and
// the transfer legs never appear. Throwaway user; runs under both desktop and mobile projects.

test.describe('insights spending band', () => {
  test('shows positive spend, nets refunds, excludes transfers', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `spending-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const cats = await get(cookie, '/categories')
    const cat = (slug: string) => {
      const c = cats.data.find((x: { slug: string }) => x.slug === slug)
      if (!c) throw new Error(`category ${slug} missing`)
      return c.id as number
    }
    const mk = (name: string) =>
      post(cookie, '/accounts', { name, institution_slug: 'manual', account_type: 'checking', currency: 'USD' })
    const a = (await mk('Spend Checking')).data.id
    const b = (await mk('Spend Savings')).data.id

    const now = new Date()
    // Stay within the current month and not after today, so the journey holds on the first days of a month.
    const day = (n: number) =>
      `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-${String(Math.min(n, now.getUTCDate())).padStart(2, '0')}`
    const tx = (account_id: number, amount: string, description: string, d: number, category_id?: number, merchant_name?: string) =>
      post(cookie, '/transactions', {
        account_id, amount, description, transaction_date: day(d), source: 'csv', category_id, merchant_name,
      })
    await tx(a, '3200.00', 'QA Salary', 1, cat('income'))
    await tx(a, '-100.00', 'QA Grocer', 2, cat('groceries'), 'QA Grocer')
    await tx(a, '30.00', 'QA Grocer refund', 3, cat('groceries'), 'QA Grocer')
    await tx(a, '-60.00', 'QA Gas station', 4, cat('gas'))
    await tx(a, '-500.00', 'QA Move out', 5, cat('transfer'))
    await tx(b, '500.00', 'QA Move in', 5, cat('transfer'))

    await signIn(page, user.email, user.password)
    await page.goto('/insights')
    const band = page.getByRole('region', { name: 'Spending', exact: true })
    await expect(band).toBeVisible()
    // Groceries 100 - 30 refund = 70; Gas = 60. Neither is a "net refund".
    const groceries = band.getByRole('listitem').filter({ hasText: 'Groceries' }).first()
    const gas = band.getByRole('listitem').filter({ hasText: 'Gas' }).first()
    await expect(groceries).toContainText('70.00')
    await expect(gas).toContainText('60.00')
    await expect(band.getByText('net refund')).toHaveCount(0)
    await expect(band).not.toContainText('−$70.00')
    // Spending bars render with a non-zero width.
    await band.getByRole('button', { name: 'Merchants', exact: true }).click()
    const bar = band.getByRole('listitem').filter({ hasText: 'QA Grocer' }).locator('.meter > span')
    const w = await bar.evaluate((el) => (el as HTMLElement).getBoundingClientRect().width)
    expect(w, 'the bar has width').toBeGreaterThan(0)
    await page.getByRole('button', { name: 'Net worth details' }).click()
    const details = page.getByRole('dialog', { name: 'Net worth' })
    // A tap shows at once: the next one may follow before the page has drawn.
    const gone = await details.getByRole('button', { name: 'Close' }).evaluate(async (el) => {
      ;(el as HTMLElement).click()
      await Promise.resolve()
      return !el.isConnected
    })
    expect(gone, 'closed within the tap').toBe(true)
    // The 500 move filed under Transfer is not spending.
    await expect(page.getByRole('region', { name: 'Cash flow', exact: true }).getByLabel(/ totals$/)).toContainText('Spending$130.00')
    await expect(page.getByRole('region', { name: 'Cash flow', exact: true }).getByLabel(/ totals$/)).not.toContainText('Spending$630.00')

    // Top merchants nets the refund (100 - 30 = 70, two rows) and lists
    // neither the salary nor the transfer legs, so its rows add up to the
    // same 130.00 spending as the headline.
    await page.getByRole('button', { name: 'Merchants', exact: true }).click()
    const merchants = page.getByRole('list', { name: 'Top merchants' })
    const grocer = merchants.getByRole('listitem').filter({ hasText: 'QA Grocer' })
    await expect(grocer).toHaveCount(1)
    await expect(grocer).toContainText('×2')
    await expect(grocer).toContainText('70.00')
    await expect(grocer).not.toContainText('100.00')
    await expect(merchants.getByRole('listitem').filter({ hasText: 'QA Gas station' })).toContainText('60.00')
    await expect(merchants.getByRole('listitem')).toHaveCount(2)
    await merchants.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-top-merchants`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    await expectNoOverflow(page)
  })
})
