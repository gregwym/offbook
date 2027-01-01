import { expect, test } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping, expectReachable } from '../fixtures/layout.mjs'
import { call, createThrowawayUser, signin, withQAClient } from '../fixtures/state.mjs'

// Household Insights last month (#619, #1283): a member moves the shared page
// back to last month and reads the same Income / Spending / Net figures and
// category rows as personal Insights, from every shared account — a
// reports-only account counts in totals, while a private account's spending
// never shows. Household figures drill into the shared report drawer (see
// sharing-details.spec.ts). Throwaway household; desktop and mobile.

test.describe('household insights spending month', () => {
  test('step back to last month: tiles and rows equal the shared rows', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const householdID = await withQAClient(async (client) => {
      const r = await client.query(
        "INSERT INTO households (name, created_at, updated_at) VALUES ('Month Household', NOW(), NOW()) RETURNING id",
      )
      return Number(r.rows[0].id)
    })
    const user = await createThrowawayUser({ suite: `hhmonth-${testInfo.project.name}`, householdID, role: 'owner' })
    const cookie = await signin(user.email, user.password)
    const cats = await call(cookie, 'GET', '/categories')
    const cat = (slug: string) => {
      const c = cats.data.find((x: { slug: string }) => x.slug === slug)
      if (!c) throw new Error(`category ${slug} missing`)
      return c as { id: number; name: string }
    }
    const account = async (name: string) =>
      (await call(cookie, 'POST', '/accounts', {
        name, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
      })).data.id as number
    const shared = await account('HH Month Joint')
    const balOnly = await account('HH Month Savings')
    const priv = await account('HH Month Private')
    await call(cookie, 'PUT', `/accounts/${shared}/shares`, { household_id: householdID, visibility: 'full_read' })
    await call(cookie, 'PUT', `/accounts/${balOnly}/shares`, { household_id: householdID, visibility: 'reports_only' })

    const now = new Date()
    const ymd = (monthOffset: number, d: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, d)).toISOString().slice(0, 10)
    const tx = (account_id: number, amount: string, description: string, date: string, category_id: number) =>
      call(cookie, 'POST', '/transactions', { account_id, amount, description, transaction_date: date, source: 'csv', category_id })
    const groceries = cat('groceries')
    const travel = cat('travel')
    // Last month on the joint account: 2,000.00 in; 150.40 groceries and
    // 60.00 travel out. This month: 25.00 groceries.
    await tx(shared, '2000.00', 'HH Month Salary', ymd(-1, 1), cat('income').id)
    await tx(shared, '-150.40', 'HH Month Grocer', ymd(-1, 9), groceries.id)
    await tx(shared, '-60.00', 'HH Month Train', ymd(-1, 14), travel.id)
    await tx(shared, '-25.00', 'HH Month Grocer today', ymd(0, 1), groceries.id)
    // A reports-only account counts in household spending totals and category
    // rows; a private account never does.
    await tx(balOnly, '-999.00', 'HH Month Hidden A', ymd(-1, 9), groceries.id)
    await tx(priv, '-777.00', 'HH Month Hidden B', ymd(-1, 9), groceries.id)

    await signIn(page, user.email, user.password)
    await page.goto('/h/insights')
    const flow = page.getByRole('region', { name: 'Cash flow', exact: true })
    const totals = flow.getByLabel(/ totals$/)
    const band = page.getByRole('region', { name: 'Spending', exact: true })
    const row = (name: string) => band.getByRole('listitem').filter({ hasText: name }).first()

    await expect(totals).toContainText('Spending$25.00')
    await expect(row(groceries.name)).toContainText('25.00')

    await choosePeriod(page, 'Last month')
    await expect(totals).toContainText('Income$2,000.00')
    await expect(totals).toContainText('Spending$1,209.40')
    await expect(totals).toContainText('+$790.60')
    await expect(row(groceries.name)).toContainText('1,149.40')
    await expect(row(travel.name)).toContainText('60.00')
    // Every shared account counts, and spending, not signed sums; private stays out.
    await expect(band).not.toContainText('777.00')
    await expect(band).not.toContainText('HH Month Hidden A')
    await expect(band).not.toContainText('net refund')
    // The household band drills into the shared report drawer, not a personal list.
    await expect(band.getByRole('button', { name: new RegExp(`${groceries.name} transactions`) })).toBeVisible()
    await expect(band.getByRole('link', { name: / transactions$/ })).toHaveCount(0)

    await band.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-household-insights-last-month`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    await expectNoClipping(page, 'household insights last month')

    // A picked bar belongs to its days: other days let it go.
    await flow.getByRole('slider').press('Home')
    await expectNoClipping(page, 'cash flow with a picked bar')
    await page.screenshot({ path: testInfo.outputPath('cash-flow-picked.png') })
    await choosePeriod(page, 'This month')
    await expect(totals).toContainText('Spending$25.00')

    // What the household sees of an account changes on its page, on a phone too.
    await page.goto('/accounts')
    await expect(page.getByRole('row').filter({ hasText: 'HH Month Joint' })).not.toContainText('Fully visible')
    await page.getByRole('link', { name: 'HH Month Joint', exact: true }).click()
    const joint = page.getByRole('region', { name: 'Account HH Month Joint' })
    await joint.getByRole('button', { name: 'Household visibility: Fully visible' }).click()
    await expectNoClipping(page, 'sharing an account')
    // On a narrow phone the button wraps to the left, with less room beside it than the menu is wide.
    const choices = page.getByRole('menu', { name: 'Household visibility' })
    const screen = page.viewportSize()!
    await expectReachable(choices)
    await page.setViewportSize({ width: 320, height: 700 })
    await expectReachable(choices)
    for (const [choice, file] of [['In household reports', 'sharing-reports-only.png'], ['Not shared', 'sharing-private.png']] as const) {
      await page.getByRole('menuitemradio', { name: choice }).click()
      await joint.getByRole('button', { name: `Household visibility: ${choice}` }).click()
      await expectReachable(choices)
      await page.screenshot({ path: testInfo.outputPath(file) })
    }
    await page.getByRole('menuitemradio', { name: 'In household reports' }).click()
    await expect(joint.getByRole('button', { name: 'Household visibility: In household reports' })).toBeVisible()
    await page.setViewportSize(screen)
    await page.screenshot({ path: testInfo.outputPath('accounts-sharing.png'), fullPage: true })
  })
})
