import { expect, test } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// Insights last month (#607): the user moves the whole page back to last month
// for the month-end review, opens that month's rows (the banner total equals
// the figure), and the way back keeps the month. Net worth, income, spending
// and net (#609), merchants and the change against the days before (#611)
// follow, and nothing is compared with days before the book's first activity
// (#692). No figure still shows this month (#617). Reading a chart never
// leaves the page. Throwaway user; desktop and mobile.

test.describe('insights spending month', () => {
  test('step back to last month and drill into its spending', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `insights-month-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const cats = await call(cookie, 'GET', '/categories')
    const cat = (slug: string) => {
      const c = cats.data.find((x: { slug: string }) => x.slug === slug)
      if (!c) throw new Error(`category ${slug} missing`)
      return c as { id: number; name: string }
    }
    const acct = (await call(cookie, 'POST', '/accounts', {
      name: 'Month Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number

    const now = new Date()
    const ymd = (monthOffset: number, d: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, d)).toISOString().slice(0, 10)
    const day = (monthOffset: number, d: number, year: boolean) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, d))
        .toLocaleString('en-US', { month: 'short', day: 'numeric', ...(year ? { year: 'numeric' } : {}), timeZone: 'UTC' })
    const lastMonth = `${day(-1, 1, false)} – ${day(0, 0, true)}`
    const today = now.getUTCDate()
    const soFar = today === 1 ? day(0, 1, true) : `${day(0, 1, false)} – ${day(0, today, true)}`
    const tx = (amount: string, description: string, date: string, category_id?: number, merchant_name?: string) =>
      call(cookie, 'POST', '/transactions', {
        account_id: acct, amount, description, transaction_date: date, source: 'csv', category_id, merchant_name,
      })
    const travel = cat('travel')
    const groceries = cat('groceries')
    // Last month: Travel 410.25 at Month Airline, Groceries 150 - 20 refund = 130
    // at Month Grocer, plus salary (income stays out). This month: 40 groceries.
    await tx('3200.00', 'Month Salary', ymd(-1, 1), cat('income').id)
    await tx('-410.25', 'MONTH AIRLINE 123', ymd(-1, 8), travel.id, 'Month Airline')
    await tx('-150.00', 'Month Grocer', ymd(-1, 10), groceries.id, 'Month Grocer')
    await tx('20.00', 'Month Grocer refund', ymd(-1, 12), groceries.id, 'Month Grocer')
    await tx('-40.00', 'Month Grocer today', ymd(0, 1), groceries.id, 'Month Grocer')

    await signIn(page, user.email, user.password)
    await page.goto('/insights')
    const cashFlow = page.getByRole('region', { name: 'Cash flow', exact: true })
    const band = page.getByRole('region', { name: 'Spending', exact: true })
    const row = (name: string) => band.getByRole('listitem').filter({ hasText: name })
    const show = (view: 'Categories' | 'Merchants' | 'Trend') => band.getByRole('button', { name: view, exact: true }).click()
    const reader = cashFlow.getByRole('slider')

    await expect(row(groceries.name)).toContainText('40.00')
    await expect(row(travel.name)).toHaveCount(0)
    // #617: the period is an inclusive human range, not the raw [from, to) window.
    await band.getByRole('button', { name: 'Spending details' }).click()
    const details = page.getByRole('dialog', { name: 'Spending' })
    await expect(details).toContainText(soFar)
    await details.getByRole('button', { name: 'Close' }).click()
    // This month: nothing in yet, 40 out (#609).
    const totals = cashFlow.getByLabel(`${soFar} totals`)
    const lastTotals = cashFlow.getByLabel(`${lastMonth} totals`)
    await expect(totals).toContainText('Income$0.00')
    await expect(totals).toContainText('Spending$40.00')
    await expect(totals).toContainText('−$40.00')
    // #658: the chart names each day and its figures as text.
    await reader.press('Home')
    await expect(reader).toHaveAttribute('aria-valuetext', `${day(0, 1, true)}: income $0.00, spending $40.00, net −$40.00`)
    await expect(cashFlow).not.toContainText(/\d{4}-\d{2}/)
    await reader.press('Escape')
    // A tap reads a day in place and goes nowhere; a second tap lets go.
    const box = (await reader.boundingBox())!
    const first = { x: box.x + 4, y: box.y + box.height / 2 }
    await page.mouse.click(first.x, first.y)
    await expect(cashFlow.getByLabel(`${day(0, 1, true)} totals`)).toContainText(`net · ${day(0, 1, true)}`)
    await expect(page).toHaveURL(/\/insights$/)
    await page.mouse.click(first.x, first.y)
    await page.mouse.move(box.x, box.y - 80)
    await expect(totals).toContainText('−$40.00')
    // 40 so far against the same days of last month, not the whole of it (#695).
    const before = (today >= 10 ? 150 : 0) - (today >= 12 ? 20 : 0)
    await show('Trend')
    await expect(row(groceries.name)).toContainText('40.00')
    await expect(row(groceries.name)).toContainText(before ? `−$${(before - 40).toFixed(2)} ▼ ${(((before - 40) / before) * 100).toFixed(0)}%` : '+$40.00 new')
    await expect(band).toContainText('Compared with')
    await band.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-insights-this-month-so-far`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    await show('Categories')
    await choosePeriod(page, 'Last month')
    await expect(row(travel.name)).toContainText('410.25')
    await expect(row(groceries.name)).toContainText('130.00')
    await expect(row('Income')).toHaveCount(0)
    // Tapping a part of the ring reads it in the middle, a second tap lets go.
    const middle = band.getByText('Total spent')
    await expect(middle).toBeVisible()
    await band.locator('.recharts-surface').scrollIntoViewIfNeeded()
    const ring = (await band.locator('.recharts-surface').boundingBox())!
    const press = async () => {
      const [x, y] = [ring.x + ring.width / 2 + Math.min(ring.width, ring.height) * 0.42, ring.y + ring.height / 2]
      if (testInfo.project.use.hasTouch) await page.touchscreen.tap(x, y)
      else await page.mouse.click(x, y)
    }
    await press()
    await expect(middle).toHaveCount(0)
    await expect(band.getByText(travel.name, { exact: true })).toHaveCount(2)
    await press()
    if (!testInfo.project.use.hasTouch) await page.mouse.move(0, 0)
    await expect(middle).toBeVisible()
    await expect(page).toHaveURL(/\/insights\?period=last-month$/)
    // Last month's totals: salary in, 410.25 + 130.00 out, the rest kept.
    await expect(lastTotals).toContainText('Income$3,200.00')
    await expect(lastTotals).toContainText('Spending$540.25')
    await expect(lastTotals).toContainText('+$2,659.75')
    // Net worth stands where it closed, and the chart ends there.
    const netWorth = page.getByRole('region', { name: 'Net worth', exact: true })
    await expect(netWorth).toContainText(`on ${day(0, 0, false)}`)
    await expect(netWorth).toContainText('$2,659.75')
    // #617: neither card that follows the month still shows this month's 40.00.
    await expect(cashFlow.getByText(/(^|[^\d,.])\$40\.00/)).toHaveCount(0)
    await expect(band.getByText(/(^|[^\d,.])\$40\.00/)).toHaveCount(0)
    await show('Merchants')
    await expect(row('Month Airline')).toContainText('410.25')
    await expect(row('Month Grocer')).toContainText('130.00')
    // Last month is the book's first month, so there is nothing earlier to
    // compare with (#692).
    await show('Trend')
    await expect(band).toContainText('No history to compare with')
    await expect(row(travel.name)).toHaveCount(0)
    await show('Categories')
    await band.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-insights-last-month`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    await expectNoClipping(page, 'insights last month')

    // Last month's Groceries opens exactly last month's two rows.
    await row(groceries.name).getByRole('link', { name: `${groceries.name} transactions` }).click()
    const banner = page.getByRole('region', { name: 'Spending drill-down' })
    await expect(banner.getByTestId('spend-total')).toContainText('130.00')
    await expect(banner).toContainText('2 transactions')
    await expect(page.getByText('Month Grocer today')).toHaveCount(0)
    await testInfo.attach(`${testInfo.project.name}-insights-last-month-drill`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    // Last month's spending total opens every row behind it, and only those.
    await page.goBack()
    await band.getByRole('button', { name: 'Spending details' }).click()
    await details.getByRole('link', { name: `${lastMonth} spending transactions` }).click()
    await expect(banner.getByTestId('spend-total')).toContainText('540.25')
    await expect(banner).toContainText('3 transactions')
    await expect(page.getByText('Month Salary')).toHaveCount(0)
    await testInfo.attach(`${testInfo.project.name}-insights-last-month-total-drill`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    // The merchant figure opens the same month too. The way back finds the
    // details still open.
    await page.goBack()
    await expect(details).toContainText(lastMonth)
    await details.getByRole('button', { name: 'Close' }).click()
    await show('Merchants')
    await expect(row('Month Airline')).toContainText('410.25')
    await row('Month Airline').getByRole('link', { name: 'Month Airline transactions' }).click()
    await expect(banner.getByTestId('spend-total')).toContainText('410.25')
    await expect(banner).toContainText('1 transaction')

    // Days before the first activity are empty and say so; "This month" returns.
    await page.goto('/insights?period=custom&from=2020-01-01&to=2020-01-31')
    await expect(band.getByText('No spending in these days.')).toBeVisible()
    await expect(cashFlow.getByText('No income or spending in these days.')).toBeVisible()
    await choosePeriod(page, 'This month')
    await expect(row(groceries.name)).toContainText('40.00')
  })
})
