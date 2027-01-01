import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow, expectReachable } from '../fixtures/layout.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// #1172, #1345: click a parent in the Sankey to grow its subcategories behind
// it and click it again to take them back. Synthetic categories and amounts
// only. Desktop and 390px mobile.
test.describe('Sankey category groups in cash flow', () => {
  test('lists income without its one parent, branches spending out of its parent and keeps details exact', async ({ page }, testInfo) => {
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
    const salaryNode = report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true })
    const spendingParentNode = report.getByRole('button', { name: `${spendingParent} $620.00, spending`, exact: true })
    // Pairs of chart labels that cover each other.
    const labelOverlaps = () => report.locator('button[data-node-key]').evaluateAll((nodes) => {
      const boxes = nodes.map((node) => ({ name: node.getAttribute('aria-label'), box: node.getBoundingClientRect() }))
      return boxes.flatMap((a, i) => boxes.slice(i + 1)
        .filter((b) => a.box.left < b.box.right - 1 && b.box.left < a.box.right - 1 && a.box.top < b.box.bottom - 1 && b.box.top < a.box.bottom - 1)
        .map((b) => `${a.name} / ${b.name}`))
    })
    await expect(report).toBeVisible()
    await expect(totals).toContainText('$4,500.00')
    await expect(totals).toContainText('$1,000.00')
    await expect(totals).toContainText('+$3,500.00')
    await expect(salaryNode).toBeVisible()
    await expect(report.getByRole('button', { name: `${freelance} $1,200.00, income`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${incomeParent} $300.00, income`, exact: true })).toBeVisible()
    await expect(spendingParentNode).toBeVisible()
    await expect(report.getByRole('button', { name: `${groceries} $380.00, spending`, exact: true })).toHaveCount(0)
    await expect(report.getByRole('button', { name: `${extras} $250.00, spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${bills} $130.00, spending`, exact: true })).toBeVisible()
    await page.evaluate(() => window.scrollTo(0, 0))
    await testInfo.attach(`${testInfo.project.name}-sankey-before`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    // Keyboard Enter on the spending parent selects it and grows its branches;
    // it stays in place and keeps focus.
    await spendingParentNode.focus()
    await page.keyboard.press('Enter')
    await expect(spendingParentNode).toBeFocused()
    await expect(spendingParentNode).toHaveAttribute('aria-expanded', 'true')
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
    await expect(incomeList.getByRole('button', { name: /^(Expand|Collapse)/ })).toHaveCount(0)
    await expectNoOverflow(page)
    expect(await labelOverlaps()).toEqual([])
    if (mobile) await page.evaluate(() => window.scrollBy(0, 60))
    await testInfo.attach(`${testInfo.project.name}-sankey-expanded`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    if (mobile) {
      const controls = [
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

    // Activating the parent again takes the branches back and keeps it selected.
    await spendingParentNode.click()
    const spendingAgain = spendingParentNode
    await expect(spendingAgain).toBeVisible()
    await expect(spendingAgain).toHaveAttribute('aria-expanded', 'false')
    await expect(spendingAgain).toHaveAttribute('aria-pressed', 'true')
    await expect(details).toContainText(`${spendingParent} · $620.00`)
    await expect(report.getByRole('button', { name: `${groceries} $380.00, spending`, exact: true })).toHaveCount(0)
    await expect(report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true })).toBeVisible()
    await expect(spendingList.getByRole('button', { name: `Expand ${spendingParent}` })).toHaveAttribute('aria-expanded', 'false')

    // Drill into an income child from the chart, and return from
    // Transactions.
    await report.getByRole('button', { name: `${salary} $3,000.00, income`, exact: true }).click()
    await expect(details).toContainText(`${salary} · $3,000.00`)
    await details.getByRole('button', { name: 'Transactions', exact: true }).click()
    const detail = page.getByRole('dialog', { name: salary })
    await expect(detail).toContainText('$3,000.00')
    await expect(detail.getByRole('button', { name: new RegExp(`Monthly Salary ${token}`) })).toBeVisible()
    await detail.getByRole('button', { name: 'Back to report' }).click()
    await expect(details).toContainText(`${salary} · $3,000.00`)

    // Clearing selection only clears it; the open group stays open until its
    // parent is activated again.
    await spendingAgain.click()
    await expect(details).toContainText(`${spendingParent} · $620.00`)
    await details.getByRole('button', { name: 'Clear selection', exact: true }).click()
    await expect(details).not.toContainText(spendingParent)
    await expect(report.getByRole('button', { name: `${groceries} $380.00, spending`, exact: true })).toBeVisible()
    await report.getByRole('button', { name: `${groceries} $380.00, spending`, exact: true }).click()
    await testInfo.attach(`${testInfo.project.name}-sankey-child`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    await spendingAgain.click()
    await expect(spendingAgain).toHaveAttribute('aria-pressed', 'true')
    await expect(totals).toContainText('$4,500.00')
    await expect(totals).toContainText('$1,000.00')
    await testInfo.attach(`${testInfo.project.name}-sankey-after`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    // Cash Flow Trend collapses from the list and keeps focus there.
    await report.getByRole('button', { name: 'Trend', exact: true }).click()
    await expect(page.getByRole('group', { name: 'Income and spending over time' })).toBeVisible()
    await spendingList.getByRole('button', { name: `Expand ${spendingParent}`, exact: true }).click()
    await spendingList.getByRole('button', { name: `${groceries} $380.00 in spending`, exact: true }).click()
    await expect(details).toContainText(`${groceries} · $380.00`)
    await expect(details.getByRole('button', { name: 'Transactions', exact: true })).toBeVisible()
    await spendingList.getByRole('button', { name: `Collapse ${spendingParent}`, exact: true }).focus()
    await page.keyboard.press('Enter')
    await expect(details).toContainText(`${spendingParent} · $620.00`)
    await expect(spendingList.getByRole('button', { name: `Expand ${spendingParent}`, exact: true })).toBeFocused()

    // A parent that is a net refund stands on the left and branches further
    // left, also while a spending parent is open on the right.
    const trips = `Weekend Trips & Getaways ${token}`
    const tripsId = await category(trips)
    await tx('260.00', `Returned Tickets ${token}`, await category(`Flights & Trains ${token}`, tripsId), 5)
    await tx('-60.00', `Small Hotel ${token}`, await category(`Hotels & Cabins ${token}`, tripsId), 5)
    await page.goto('/reports?tab=cash-flow')
    await expect(totals).toContainText('$800.00')
    const tripsNode = report.getByRole('button', { name: `${trips} refunds $200.00, spending`, exact: true })
    for (const node of [spendingParentNode, tripsNode]) {
      await expect(node).toBeVisible()
      if ((await node.getAttribute('aria-expanded')) === 'false') await node.click()
      await expect(node).toHaveAttribute('aria-expanded', 'true')
    }
    await expect(report.getByRole('button', { name: `Flights & Trains ${token} refunds $260.00, spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `Hotels & Cabins ${token} $60.00, spending`, exact: true })).toBeVisible()
    await expect(report.getByRole('button', { name: `${groceries} $380.00, spending`, exact: true })).toBeVisible()
    await expectNoOverflow(page)
    expect(await labelOverlaps()).toEqual([])
    await page.screenshot({ path: testInfo.outputPath('both-open.png') })
  })
})
