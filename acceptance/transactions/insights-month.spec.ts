import { expect, test, type Page } from '@playwright/test'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { createThrowawayUser } from '../fixtures/state.mjs'

// Insights month stepper (#607): the user steps cash flow and spending back to
// last month for the month-end review, opens that month's rows (the banner
// total equals the figure), and "This month" returns. Income, spending and net
// (#609), merchants and the trend against the average (#611) follow, and the
// average spans only months since the book's first activity (#692). Once
// stepped back, no figure still shows this month (#617). Reading a chart never
// leaves the page. Throwaway user; desktop and mobile.

test.describe('insights spending month', () => {
  test('step back to last month and drill into its spending', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `insights-month-${testInfo.project.name}` })
    const cookie = await apiSignin(user.email, user.password)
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
    const label = (monthOffset: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, 1))
        .toLocaleString('en-US', { month: 'long', year: 'numeric', timeZone: 'UTC' })
    const short = (monthOffset: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, 1))
        .toLocaleString('en-US', { month: 'short', year: 'numeric', timeZone: 'UTC' })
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
    const stepper = page.getByRole('navigation', { name: 'Spending month' })
    const cashFlow = page.getByRole('region', { name: 'Cash flow', exact: true })
    const band = page.getByRole('region', { name: 'Spending', exact: true })
    const row = (name: string) => band.getByRole('listitem').filter({ hasText: name })
    const show = (view: 'Categories' | 'Merchants' | 'Trend') => band.getByRole('button', { name: view, exact: true }).click()
    const reader = cashFlow.getByRole('slider')

    await expect(stepper).toContainText(short(0))
    await expect(stepper.getByRole('button', { name: 'Next month' })).toBeDisabled()
    await expect(row(groceries.name)).toContainText('40.00')
    await expect(row(travel.name)).toHaveCount(0)
    // #617: the period is an inclusive human range, not the raw [from, to) window.
    const day = (monthOffset: number, d: number, year: boolean) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, d))
        .toLocaleString('en-US', { month: 'short', day: 'numeric', ...(year ? { year: 'numeric' } : {}), timeZone: 'UTC' })
    await band.getByRole('button', { name: 'Spending details' }).click()
    const details = page.getByRole('dialog', { name: 'Spending' })
    await expect(details).toContainText(`${day(0, 1, false)} – ${day(1, 0, true)}`)
    await details.getByRole('button', { name: 'Close' }).click()
    // This month: nothing in yet, 40 out (#609).
    const totals = (monthOffset: number) => cashFlow.getByLabel(`${label(monthOffset)} totals`)
    await expect(totals(0)).toContainText('Income$0.00')
    await expect(totals(0)).toContainText('Spending$40.00')
    await expect(totals(0)).toContainText('−$40.00')
    // #658: the chart names the month and its figures as text.
    await expect(reader).toHaveAttribute('aria-valuetext', new RegExp(`${label(0)}.*−\\$40\\.00`))
    await expect(cashFlow).not.toContainText(/\d{4}-\d{2}/)
    // A tap reads last month in place and goes nowhere; a second tap lets go.
    const box = (await reader.boundingBox())!
    const first = { x: box.x + box.width / 4, y: box.y + box.height / 2 }
    await page.mouse.click(first.x, first.y)
    await expect(totals(-1)).toContainText('+$2,659.75')
    await expect(page).toHaveURL(/\/insights$/)
    await page.mouse.click(first.x, first.y)
    await page.mouse.move(box.x, box.y - 80)
    await expect(totals(0)).toContainText('−$40.00')
    // 40 so far this month vs. last month's 130. The book starts last month,
    // so the average is that one month (#692), not 130 spread over 5 months.
    // This month is in progress, so the 130 is pro-rated to today (#695):
    // 130 × day/days-in-month, not the full month (which read as ▼ 69% on
    // the 1st whatever the pace).
    const today = now.getUTCDate()
    const monthDays = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 0)).getUTCDate()
    const typical = (130 * today) / monthDays
    const pct = ((40 - typical) / typical) * 100
    await show('Trend')
    await expect(row(groceries.name)).toContainText('40.00')
    await expect(row(groceries.name)).toContainText(
      Math.abs(pct) < 1 ? 'on pace' : `${pct > 0 ? '▲' : '▼'} ${Math.abs(pct).toFixed(0)}%`)
    await expect(band).toContainText(
      `So far vs. typical by this date: the average of the previous month, scaled to ${today} of ${monthDays} days.`)
    await band.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-insights-this-month-so-far`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    await show('Categories')
    await stepper.getByRole('button', { name: 'Previous month' }).click()
    await expect(stepper).toContainText(short(-1))
    await expect(row(travel.name)).toContainText('410.25')
    await expect(row(groceries.name)).toContainText('130.00')
    await expect(row('Income')).toHaveCount(0)
    await expect(stepper.getByRole('button', { name: 'Next month' })).toBeEnabled()
    // Tapping a part of the ring reads it in the middle, a second tap lets go.
    const middle = band.getByText('Total spent')
    await expect(middle).toBeVisible()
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
    await expect(page).toHaveURL(/\/insights$/)
    // Last month's totals: salary in, 410.25 + 130.00 out, the rest kept.
    await expect(totals(-1)).toContainText('Income$3,200.00')
    await expect(totals(-1)).toContainText('Spending$540.25')
    await expect(totals(-1)).toContainText('+$2,659.75')
    // The chart now ends at last month.
    await expect(reader).toHaveAttribute('aria-valuemax', '0')
    await expect(reader).toHaveAttribute('aria-valuetext', new RegExp(label(-1)))
    // #617: neither card that follows the month still shows this month's 40.00.
    await expect(cashFlow.getByText(/(^|[^\d,.])\$40\.00/)).toHaveCount(0)
    await expect(band.getByText(/(^|[^\d,.])\$40\.00/)).toHaveCount(0)
    await show('Merchants')
    await expect(row('Month Airline')).toContainText('410.25')
    await expect(row('Month Grocer')).toContainText('130.00')
    // The trend follows the stepper (#611). Last month is the book's first
    // month, so there is nothing earlier to compare with (#692).
    await show('Trend')
    await expect(band).toContainText('No earlier month to compare with yet')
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
    await stepper.getByRole('button', { name: 'Previous month' }).click()
    await band.getByRole('button', { name: 'Spending details' }).click()
    await details.getByRole('link', { name: `${label(-1)} spending transactions` }).click()
    await expect(banner.getByTestId('spend-total')).toContainText('540.25')
    await expect(banner).toContainText('3 transactions')
    await expect(page.getByText('Month Salary')).toHaveCount(0)
    await testInfo.attach(`${testInfo.project.name}-insights-last-month-total-drill`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    // The merchant figure opens the same month too.
    await page.goBack()
    await stepper.getByRole('button', { name: 'Previous month' }).click()
    await show('Merchants')
    await expect(row('Month Airline')).toContainText('410.25')
    await row('Month Airline').getByRole('link', { name: 'Month Airline transactions' }).click()
    await expect(banner.getByTestId('spend-total')).toContainText('410.25')
    await expect(banner).toContainText('1 transaction')

    // Two months back is empty and says so; "This month" returns.
    await page.goto('/insights')
    await stepper.getByRole('button', { name: 'Previous month' }).click()
    await stepper.getByRole('button', { name: 'Previous month' }).click()
    await expect(band.getByText(`No spending in ${label(-2)}.`)).toBeVisible()
    await expect(totals(-2)).toHaveCount(0)
    await stepper.getByRole('button', { name: 'This month' }).click()
    await expect(stepper).toContainText(short(0))
    await expect(row(groceries.name)).toContainText('40.00')
    await expect(stepper.getByRole('button', { name: 'Next month' })).toBeDisabled()
  })
})

async function apiSignin(email: string, password: string) {
  const res = await fetch(`${acceptanceAPIURL()}/auth/signin`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ email, password }),
  })
  if (!res.ok) throw new Error(`signin ${res.status}`)
  return res.headers.get('set-cookie')!.split(';')[0]
}

async function call(cookie: string, method: string, path: string, body?: unknown) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, {
    method,
    headers: { 'content-type': 'application/json', cookie },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`${method} ${path} ${res.status} ${await res.text()}`)
  return res.json()
}

async function signIn(page: Page, email: string, password: string) {
  await page.goto('/signin')
  await page.getByLabel(/email/i).fill(email)
  await page.getByLabel(/password/i).fill(password)
  await page.getByRole('button', { name: /sign in/i }).click()
  await page.waitForURL(/\/insights|\/h\/insights|\/accounts/)
}
