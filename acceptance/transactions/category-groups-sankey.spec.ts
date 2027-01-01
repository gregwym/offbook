import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow, expectReachable } from '../fixtures/layout.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// #1172 final batch: click a parent block or label in the Sankey itself to
// select and expand it, then collapse it from the selection bar. Synthetic
// categories and amounts only. Desktop and 390px mobile.
test.describe('Sankey category groups in cash flow', () => {
  test('expands income and spending from the chart, collapses from the selection bar and keeps details exact', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const mobile = testInfo.project.name === 'mobile-chromium'
    if (mobile) await page.setViewportSize({ width: 390, height: 852 })
    const user = await createThrowawayUser({ suite: `category-groups-sankey-${testInfo.project.name}`, admin: true })
    const cookie = await signin(user.email, user.password)
    const token = Math.random().toString(36).slice(2, 8)
    const incomeParent = 'Income'
    const salary = `Salary & Wages ${token}`
    const freelance = `Freelance & Side Projects ${token}`
    const spendingParent = `Household Kitchen & Pantry Essentials ${token}`
    const groceries = `Market Runs & Fresh Produce ${token}`
    const restaurants = `Evening Takeaways & Noodles ${token}`
    const extras = `Home Furnishings & Extras ${token}`
    const bills = `Monthly Household Bills ${token}`
    const category = async (name: string, parent?: number) =>
      (await call(cookie, 'POST', '/categories', { name, parent_id: parent ?? null })).data.id as number
    const all = (await call(cookie, 'GET', '/categories')).data as Array<{ id: number; slug: string }>
    const seedIncome = all.find((category) => category.slug === 'income')
    if (!seedIncome) throw new Error('Income category missing from the shared catalog seed')
    const incomeParentId = seedIncome.id
    const salaryId = await category(salary, incomeParentId)
    const freelanceId = await category(freelance, incomeParentId)
    const spendingParentId = await category(spendingParent)
    const groceriesId = await category(groceries, spendingParentId)
    const restaurantsId = await category(restaurants, spendingParentId)
    const extrasId = await category(extras)
    const billsId = await category(bills)
    const acct = (await call(cookie, 'POST', '/accounts', {
      name: 'Sankey Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const now = new Date()
    // Stay within the current month and not after today, so the journey holds on the first days of a month.
    const day = (n: number) =>
      `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-${String(Math.min(n, now.getUTCDate())).padStart(2, '0')}`
    const tx = (amount: string, description: string, category_id: number, n: number) =>
      call(cookie, 'POST', '/transactions', {
        account_id: acct, amount, description, transaction_date: day(n), source: 'csv', category_id,
      })
    await tx('300.00', `Direct Retainer ${token}`, incomeParentId, 1)
    await tx('3000.00', `Monthly Salary ${token}`, salaryId, 2)
    await tx('1200.00', `Side Projects ${token}`, freelanceId, 3)
    await tx('-30.00', `Direct Grocer ${token}`, spendingParentId, 2)
    await tx('-380.00', `Market Basket ${token}`, groceriesId, 3)
    await tx('-210.00', `Noodle Night ${token}`, restaurantsId, 4)
    await tx('-250.00', `Home Goods ${token}`, extrasId, 5)
    await tx('-130.00', `Monthly Bills ${token}`, billsId, 6)

    await signIn(page, user.email, user.password)
    await page.goto('/reports?tab=cash-flow')
    const report = page.getByRole('region', { name: 'Cash flow report' })
    const totals = page.getByLabel('Report totals', { exact: true })
    const details = page.getByLabel('Selection details', { exact: true })
    const incomeParentNode = report.getByRole('button', { name: `${incomeParent} $4,500.00, income`, exact: true })
    const spendingParentNode = report.getByRole('button', { name: `${spendingParent} $620.00, spending`, exact: true })
    await expect(report).toBeVisible()
    await expect(totals).toContainText('$4,500.00')
    await expect(totals).toContainText('$1,000.00')
    await expect(totals).toContainText('+$3,500.00')
    await expect(incomeParentNode).toBeVisible()
    await expect(spendingParentNode).toBeVisible()
    await expect(report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true })).toHaveCount(0)
    await expect(report.getByRole('button', { name: `${groceries} $380.00, spending`, exact: true })).toHaveCount(0)
    await expect(report.getByRole('button', { name: `${extras} $250.00, spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${bills} $130.00, spending`, exact: true })).toBeVisible()
    await page.evaluate(() => window.scrollTo(0, 0))
    await testInfo.attach(`${testInfo.project.name}-sankey-before`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    // Keyboard Enter on the income parent selects it, opens the group and
    // keeps focus usable on the selection bar's Collapse action.
    await incomeParentNode.focus()
    await page.keyboard.press('Enter')
    await expect(details).toContainText(`${incomeParent} · $4,500.00`)
    const collapse = details.getByRole('button', { name: 'Collapse', exact: true })
    await expect(collapse).toBeFocused()
    await expect(incomeParentNode).toHaveCount(0)
    await expect(report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${freelance} $1,200.00, income`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `Directly in ${incomeParent} $300.00, income`, exact: true })).toBeVisible()
    await expect(totals).toContainText('$4,500.00')

    // Opening the spending parent from the chart leaves the income group open.
    await spendingParentNode.click()
    await expect(details).toContainText(`${spendingParent} · $620.00`)
    await expect(report.getByRole('button', { name: `${groceries} $380.00, spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${restaurants} $210.00, spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `Directly in ${spendingParent} $30.00, spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${extras} $250.00, spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${bills} $130.00, spending`, exact: true })).toBeVisible()
    await expect(totals).toContainText('$1,000.00')
    const spendingList = page.getByRole('region', { name: 'Spending by category' })
    const incomeList = page.getByRole('region', { name: 'Income by category' })
    await expect(spendingList.getByRole('button', { name: `Collapse ${spendingParent}` })).toHaveAttribute('aria-expanded', 'true')
    await expect(incomeList.getByRole('button', { name: `Collapse ${incomeParent}` })).toHaveAttribute('aria-expanded', 'true')
    await expectNoOverflow(page)
    if (mobile) await page.evaluate(() => window.scrollBy(0, 60))
    await testInfo.attach(`${testInfo.project.name}-sankey-expanded`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    if (mobile) {
      const controls = [
        details.getByRole('button', { name: 'Collapse', exact: true }),
        details.getByRole('button', { name: 'Transactions', exact: true }),
        details.getByRole('button', { name: 'Clear selection', exact: true }),
      ]
      for (const control of controls) await expectReachable(control)
      const boxes = await Promise.all(controls.map((control) => control.boundingBox()))
      for (let i = 0; i < boxes.length; i++) {
        expect(boxes[i], 'selection control is rendered').not.toBeNull()
        for (let j = i + 1; j < boxes.length; j++) {
          expect(boxes[j], 'selection control is rendered').not.toBeNull()
          const a = boxes[i]!
          const b = boxes[j]!
          expect(a.x + a.width <= b.x + 0.5 || b.x + b.width <= a.x + 0.5, 'selection controls do not overlap').toBe(true)
        }
      }
      // The last list row stays above the fixed selection bar and bottom nav.
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight))
      await expectReachable(spendingList.getByRole('button', { name: `${bills} $130.00 in spending`, exact: true }))
      await expectReachable(incomeList.getByRole('button', { name: `${freelance} $1,200.00 in income`, exact: true }))
      await page.evaluate(() => window.scrollTo(0, 0))
    }

    // Collapsing the spending selection keeps its parent selected and returns
    // focus to the parent block in the chart; income stays open.
    await collapse.click()
    const spendingAgain = report.getByRole('button', { name: `${spendingParent} $620.00, spending`, exact: true })
    await expect(spendingAgain).toBeVisible()
    await expect(spendingAgain).toBeFocused()
    await expect(spendingAgain).toHaveAttribute('aria-pressed', 'true')
    await expect(details).toContainText(`${spendingParent} · $620.00`)
    await expect(report.getByRole('button', { name: `${groceries} $380.00, spending`, exact: true })).toHaveCount(0)
    await expect(report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true })).toBeVisible()
    await expect(spendingList.getByRole('button', { name: `Expand ${spendingParent}` })).toHaveAttribute('aria-expanded', 'false')

    // Drill into an income child from the chart, return from Transactions and
    // collapse to the same-direction parent.
    await report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true }).click()
    await expect(details).toContainText(`${salary} · $3,000.00`)
    await details.getByRole('button', { name: 'Transactions', exact: true }).click()
    const detail = page.getByRole('dialog', { name: salary })
    await expect(detail).toContainText('$3,000.00')
    await expect(detail.getByRole('button', { name: new RegExp(`Monthly Salary ${token}`) })).toBeVisible()
    await detail.getByRole('button', { name: 'Back to report' }).click()
    await expect(details).toContainText(`${salary} · $3,000.00`)
    await details.getByRole('button', { name: 'Collapse', exact: true }).click()
    const incomeAgain = report.getByRole('button', { name: `${incomeParent} $4,500.00, income`, exact: true })
    await expect(incomeAgain).toBeVisible()
    await expect(incomeAgain).toBeFocused()
    await expect(details).toContainText(`${incomeParent} · $4,500.00`)
    await expect(report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true })).toHaveCount(0)

    // Clearing selection only clears it; the open group stays open until the
    // selection bar collapses it.
    await incomeAgain.click()
    await expect(details).toContainText(`${incomeParent} · $4,500.00`)
    await details.getByRole('button', { name: 'Clear selection', exact: true }).click()
    await expect(details).not.toContainText(incomeParent)
    await expect(details.getByRole('button', { name: 'Collapse', exact: true })).toHaveCount(0)
    await expect(report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true })).toBeVisible()
    await report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true }).click()
    await details.getByRole('button', { name: 'Collapse', exact: true }).click()
    await expect(incomeAgain).toBeFocused()
    await expect(incomeAgain).toHaveAttribute('aria-pressed', 'true')
    await expect(totals).toContainText('$4,500.00')
    await expect(totals).toContainText('$1,000.00')
    await testInfo.attach(`${testInfo.project.name}-sankey-after`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    // Cash Flow Trend keeps its existing list-only collapse: no new
    // selection-bar action appears and keyboard collapse keeps focus on the
    // list control instead of a chart button that is not rendered there.
    await report.getByRole('button', { name: 'Trend', exact: true }).click()
    await expect(page.getByRole('group', { name: 'Income and spending over time' })).toBeVisible()
    await spendingList.getByRole('button', { name: `Expand ${spendingParent}`, exact: true }).click()
    await spendingList.getByRole('button', { name: `${groceries} $380.00 in spending`, exact: true }).click()
    await expect(details).toContainText(`${groceries} · $380.00`)
    await expect(details.getByRole('button', { name: 'Collapse', exact: true })).toHaveCount(0)
    await expect(details.getByRole('button', { name: 'Transactions', exact: true })).toBeVisible()
    await spendingList.getByRole('button', { name: `Collapse ${spendingParent}`, exact: true }).focus()
    await page.keyboard.press('Enter')
    await expect(details).toContainText(`${spendingParent} · $620.00`)
    await expect(details.getByRole('button', { name: 'Collapse', exact: true })).toHaveCount(0)
    await expect(spendingList.getByRole('button', { name: `Expand ${spendingParent}`, exact: true })).toBeFocused()
  })
})
