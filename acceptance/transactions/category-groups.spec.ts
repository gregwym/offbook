import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// #1172: parent category totals first, with a disclosure that expands one
// group's children and direct postings in place while every total stays the
// same. Synthetic categories and amounts only. Desktop and 390px mobile.
test.describe('category groups in Insights and Reports', () => {
  test('expands a parent in Insights and Reports and keeps totals, filters and transactions exact', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `category-groups-${testInfo.project.name}`, admin: true })
    const cookie = await signin(user.email, user.password)
    const token = Math.random().toString(36).slice(2, 8)
    const parentName = `Family Dining & Pantry Essentials ${token}`
    const marketName = `Market Basics ${token}`
    const noodleName = `Noodle Evenings ${token}`
    const extrasName = `Home Goods ${token}`
    const billsName = `Utilities ${token}`
    const category = async (name: string, parent?: number) =>
      (await call(cookie, 'POST', '/categories', { name, parent_id: parent ?? null })).data.id as number
    const parent = await category(parentName)
    const market = await category(marketName, parent)
    const noodle = await category(noodleName, parent)
    const extras = await category(extrasName)
    const bills = await category(billsName)
    const all = (await call(cookie, 'GET', '/categories')).data as Array<{ id: number; slug: string }>
    const income = all.find((c) => c.slug === 'income')
    if (!income) throw new Error('Income category missing from the shared catalog seed')
    const acct = (await call(cookie, 'POST', '/accounts', {
      name: 'Group Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const now = new Date()
    // Stay within the current month and not after today, so the journey holds on the first days of a month.
    const day = (n: number) =>
      `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-${String(Math.min(n, now.getUTCDate())).padStart(2, '0')}`
    const tx = (amount: string, description: string, category_id: number, n: number) =>
      call(cookie, 'POST', '/transactions', {
        account_id: acct, amount, description, transaction_date: day(n), source: 'csv', category_id,
      })
    await tx('3000.00', `Group Pay ${token}`, income.id, 1)
    await tx('-30.00', `Group Direct ${token}`, parent, 2)
    await tx('-380.00', `Group Market ${token}`, market, 3)
    await tx('-210.00', `Group Noodle ${token}`, noodle, 4)
    await tx('-250.00', `Group Extras ${token}`, extras, 5)
    await tx('-130.00', `Group Bills ${token}`, bills, 6)

    await signIn(page, user.email, user.password)

    // Insights: one row per parent first; expanding adds the three components.
    await page.goto('/insights')
    const band = page.getByRole('region', { name: 'Spending', exact: true })
    await expect(band).toBeVisible()
    const parentRow = band.getByRole('listitem').filter({ hasText: parentName }).first()
    await expect(parentRow).toContainText('620.00')
    await expect(band.getByRole('listitem').filter({ hasText: marketName })).toHaveCount(0)
    await expect(band.getByRole('button', { name: 'Spending details' })).toBeVisible()
    await band.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-insights-before`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    await band.getByRole('button', { name: `Expand ${parentName}` }).click()
    await expect(parentRow).toContainText('620.00')
    await expect(band.getByRole('listitem').filter({ hasText: marketName }).first()).toContainText('380.00')
    await expect(band.getByRole('listitem').filter({ hasText: noodleName }).first()).toContainText('210.00')
    await expect(band.getByRole('listitem').filter({ hasText: `Directly in ${parentName}` }).first()).toContainText('30.00')
    await expect(band.getByRole('listitem').filter({ hasText: extrasName }).first()).toContainText('250.00')
    await expect(band.getByRole('listitem').filter({ hasText: billsName }).first()).toContainText('130.00')
    await expectNoOverflow(page)
    await testInfo.attach(`${testInfo.project.name}-insights-after`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    await band.getByRole('button', { name: 'Spending details' }).click()
    const spendingDetail = page.getByRole('dialog', { name: 'Spending' })
    await expect(spendingDetail).toContainText('Total spent$1,000.00')
    await expect(spendingDetail.getByRole('listitem').filter({ hasText: marketName }).first()).toContainText('380.00')
    await spendingDetail.getByRole('button', { name: 'Close' }).click()

    // Reports → Spending: the parent slice is replaced in the chart, kept as
    // the list heading, and the child opens its own transactions.
    await page.goto('/reports?tab=spending')
    const report = page.getByRole('region', { name: 'Spending report' })
    await expect(report).toBeVisible()
    await expect(report.getByRole('button', { name: `${parentName} $620.00 in spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${marketName} $380.00`, exact: true })).toHaveCount(0)
    await report.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-reports-before`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    await report.getByRole('button', { name: `Expand ${parentName}` }).click()
    await expect(report.getByRole('button', { name: `${parentName} $620.00`, exact: true })).toHaveCount(0)
    await expect(report.getByRole('button', { name: `${marketName} $380.00`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${noodleName} $210.00`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `Directly in ${parentName} $30.00`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${parentName} $620.00 in spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${marketName} $380.00 in spending`, exact: true })).toBeVisible()
    await expect(report).toContainText('$1,000.00')
    await expectNoOverflow(page)
    await testInfo.attach(`${testInfo.project.name}-reports-after`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    await report.getByRole('button', { name: `${marketName} $380.00 in spending`, exact: true }).click()
    const selection = report.getByLabel('Selection details')
    await expect(selection).toContainText(`${marketName} · $380.00`)
    await selection.getByRole('button', { name: 'Transactions' }).click()
    const detail = page.getByRole('dialog', { name: marketName })
    await expect(detail).toContainText('1 transaction')
    await expect(detail).toContainText('$380.00')
    await expect(detail.getByRole('button', { name: /Group Market/ })).toBeVisible()
    await testInfo.attach(`${testInfo.project.name}-reports-child-detail`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    await detail.getByRole('button', { name: 'Back to report' }).click()

    // Filter to the child only: its parent remains a one-child group, the
    // filtered total and detail stay exact and no sibling or parent row comes back.
    await page.getByRole('button', { name: /^Filters/ }).click()
    const filters = page.getByRole('dialog', { name: 'Filters' })
    await filters.getByRole('button', { name: `Expand ${parentName}` }).click()
    await filters.getByRole('checkbox', { name: marketName }).check()
    await filters.getByRole('button', { name: 'Apply filters' }).click()
    await expect(page.getByText(`Category · ${marketName}`)).toBeVisible()
    const filtered = page.getByRole('region', { name: 'Spending report' })
    await expect(filtered.getByRole('button', { name: `${parentName} $380.00 in spending`, exact: true })).toBeVisible()
    await expect(filtered).toContainText('$380.00')
    // The still-valid open group stays open through the filter change.
    await expect(filtered.getByRole('button', { name: `Collapse ${parentName}` })).toBeVisible()
    await expect(filtered.getByRole('button', { name: `${marketName} $380.00 in spending`, exact: true })).toBeVisible()
    await expect(filtered.getByRole('button', { name: new RegExp(noodleName) })).toHaveCount(0)
    await filtered.getByRole('button', { name: `${parentName} $380.00 in spending`, exact: true }).click()
    await expect(filtered.getByLabel('Selection details')).toContainText(`${parentName} · $380.00`)
    await filtered.getByLabel('Selection details').getByRole('button', { name: 'Transactions' }).click()
    const filteredDetail = page.getByRole('dialog', { name: parentName })
    await expect(filteredDetail).toContainText('$380.00')
    await expect(filteredDetail.getByRole('button', { name: /Group Market/ })).toBeVisible()
    await expect(filteredDetail.getByRole('button', { name: /Group Noodle/ })).toHaveCount(0)
    await testInfo.attach(`${testInfo.project.name}-reports-filtered-child`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    await filteredDetail.getByRole('button', { name: 'Back to report' }).click()

    // Filter to the parent's direct postings only.
    await page.getByRole('button', { name: /^Filters/ }).click()
    await filters.getByRole('checkbox', { name: marketName }).uncheck()
    await filters.getByRole('checkbox', { name: `Directly in ${parentName}` }).check()
    await filters.getByRole('button', { name: 'Apply filters' }).click()
    await expect(filtered.getByRole('button', { name: `${parentName} $30.00 in spending`, exact: true })).toBeVisible()
    expect(new URL(page.url()).searchParams.get('category_id')).toBe(String(parent))

    // Treemap: expanding divides the parent's rectangle; the others stay put.
    await page.goto('/reports?tab=spending&spending_chart=treemap')
    const treemap = page.getByRole('group', { name: 'Spending treemap' })
    const tile = (name: string) => treemap.getByRole('button', { name, exact: true })
    const boxes = async () => Promise.all([`${extrasName} $250.00`, `${billsName} $130.00`]
      .map((name) => tile(name).getAttribute('style')))
    await expect(tile(`${parentName} $620.00`)).toBeVisible()
    const before = await boxes()
    await page.getByRole('button', { name: `Expand ${parentName}` }).click()
    await expect(tile(`${marketName} $380.00`)).toBeVisible()
    await expect(tile(`Directly in ${parentName} $30.00`)).toBeVisible()
    expect(await boxes()).toEqual(before)
    await treemap.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-reports-treemap-expanded`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
  })
})
