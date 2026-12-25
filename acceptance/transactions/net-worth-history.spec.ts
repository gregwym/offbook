import { expect, test } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, post, signin } from '../fixtures/state.mjs'

// Daily Driver gate 1 / #374 journey: Insights shows an exact net-worth
// headline for manual accounts with dated history, the page's time period
// (3M by day, 6M by week, 1Y by month, 3Y by quarter) refetches without
// breaking the headline, a reload keeps the choice, earlier closes include the
// opening balance (#528), the trend starts at the first day with data instead
// of a run of $0 points (#618), and neither viewport overflows. Throwaway user; desktop + mobile projects.

test.describe('net worth history journey', () => {
  test('headline is exact and the range selector extends the trend', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `networth-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const mk = (name: string, balance: string) =>
      post(cookie, '/accounts', {
        name, institution_slug: 'manual', account_type: 'checking', currency: 'USD', balance,
      })
    const a = (await mk('NW Checking', '1000.10')).data.id as number
    const b = (await mk('NW Savings', '2500.55')).data.id as number

    const monthsAgo = (m: number) => {
      const d = new Date()
      d.setUTCDate(15)
      d.setUTCMonth(d.getUTCMonth() - m)
      return d.toISOString().slice(0, 10)
    }
    const tx = (account_id: number, amount: string, description: string, m: number) =>
      post(cookie, '/transactions', {
        account_id, amount, description, transaction_date: monthsAgo(m), source: 'csv',
      })
    await tx(a, '-120.25', 'NW Rent top-up', 2)
    await tx(b, '300.00', 'NW Old bonus', 8)
    // Exact sum: 1000.10 + 2500.55 - 120.25 + 300.00 = 3680.40
    const expected = '3,680.40'

    await signIn(page, user.email, user.password)
    await page.goto('/insights')
    const band = page.getByRole('region', { name: 'Net worth', exact: true })
    await expect(band).toContainText(expected)
    await expect(band).not.toContainText('partial')

    const series: Record<string, { date: string; total: string }[]> = {}
    for (const [label, interval] of [['3M', 'day'], ['6M', 'week'], ['1Y', 'month'], ['3Y', 'quarter']] as const) {
      const response = page.waitForResponse((r) => r.url().includes('/dashboard/net-worth') && r.url().includes(`interval=${interval}`))
      await choosePeriod(page, label)
      const points = (series[label] = (await (await response).json()).data)
      await expect(band.getByRole('slider')).toHaveAttribute('aria-valuemax', String(points.length - 1))
      await expect(page.getByRole('alert')).toHaveCount(0)
      // The headline is today's and never changes with the period.
      await expect(band).toContainText(expected)
      expect(points.at(-1)!.total).toMatch(/^3680\.4/)
      // #618: nothing before the oldest row, so no $0 run-up.
      expect(points.every((p) => Number(p.total) > 0)).toBe(true)
    }
    expect(series['3M'].length).toBeGreaterThan(88)
    expect(series['6M'].length).toBeGreaterThan(26)
    expect(series['6M'].length).toBeLessThan(30)
    // The book is eight months old: nine month-ends, in three or four quarters.
    expect(series['1Y']).toHaveLength(9)
    expect([3, 4]).toContain(series['3Y'].length)
    expect(series['1Y'][0].date.slice(0, 7)).toBe(monthsAgo(8).slice(0, 7))

    // #528: opening balances are dated today but are the day-0 anchor, so
    // month-ends that hold older rows include the starting balance instead
    // of only the flows (which would read 179.75 / 300.00 here).
    const pointAt = (m: number) => series['1Y'].find((p) => p.date.startsWith(monthsAgo(m).slice(0, 7)))?.total
    expect(pointAt(2)).toMatch(/^3680\.4/)
    expect(pointAt(5)).toMatch(/^2800\.55/)
    await band.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-net-worth-3y`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    await expectNoOverflow(page)

    await page.reload()
    await expect(band).toContainText(expected)
    await expect(band).toContainText('Quarterly')
  })
})
