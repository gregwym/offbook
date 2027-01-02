import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { budgetRow, openBudget } from '../fixtures/budget.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// Budget history (#577): the Budgets page steps back to last month and shows
// each monthly budget's actual for that month (refunds net), its "See
// transactions" link opens the same total, and "next" stops at the current
// month. Raising a limit applies from this month on: last month keeps the
// limit it had (#580). Throwaway user; desktop and mobile projects.

test.describe('budget history', () => {
  test('step back to last month and see that month against the budget', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `budget-history-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const cats = await call(cookie, 'GET', '/categories')
    const cat = (slug: string) => {
      const c = cats.data.find((x: { slug: string }) => x.slug === slug)
      if (!c) throw new Error(`category ${slug} missing`)
      return c as { id: number; name: string }
    }
    const acct = (await call(cookie, 'POST', '/accounts', {
      name: 'History Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number

    const now = new Date()
    const ymd = (monthOffset: number, d: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, d)).toISOString().slice(0, 10)
    const tx = (amount: string, description: string, date: string, category_id: number) =>
      call(cookie, 'POST', '/transactions', {
        account_id: acct, amount, description, transaction_date: date, source: 'csv', category_id,
      })
    const groceries = cat('groceries')
    const gas = cat('gas')
    // Last month: 150 - 20 refund = 130. This month: 40.
    await tx('-150.00', 'History Grocer', ymd(-1, 10), groceries.id)
    await tx('20.00', 'History Grocer refund', ymd(-1, 12), groceries.id)
    await tx('-40.00', 'History Grocer today', ymd(0, 1), groceries.id)
    await call(cookie, 'POST', '/budgets', { category_id: groceries.id, period: 'monthly', amount: '200.00' })
    await call(cookie, 'POST', '/budgets', { category_id: gas.id, period: 'weekly', amount: '25.00' })

    await signIn(page, user.email, user.password)
    await page.goto('/budgets')
    const monthButton = page.getByRole('button', { name: /^Budget month: / })
    const previous = page.getByRole('button', { name: 'Previous month' })
    const next = page.getByRole('button', { name: 'Next month' })
    const pickMonth = async (name: string) => {
      await monthButton.click()
      await page.getByRole('dialog', { name: 'Budget month' }).getByRole('button', { name, exact: true }).click()
    }
    const fullLabel = (monthOffset: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, 1))
        .toLocaleString('en-US', { month: 'long', year: 'numeric', timeZone: 'UTC' })
    const card = (name: string) => budgetRow(page, name)
    await expect(monthButton).toHaveAccessibleName('Budget month: This month')
    await expect(next).toBeDisabled()
    await expect(card(groceries.name)).toContainText('40.00')
    await expect(card(gas.name)).toBeVisible()

    // Raise Groceries to 300 this month (#580).
    const drawer = await openBudget(page, groceries.name)
    await drawer.getByRole('button', { name: `Edit ${groceries.name} budget` }).click()
    const editor = page.getByRole('dialog', { name: 'Edit budget' })
    await editor.getByLabel('Amount').fill('300.00')
    await editor.getByRole('button', { name: 'Save' }).click()
    await expect(editor).toBeHidden()
    await expect(card(groceries.name)).toContainText('of $300.00')
    await expect(card(groceries.name)).toContainText('$260.00 remaining')

    await previous.click()
    await expect(monthButton).toHaveAccessibleName('Budget month: Last month')
    const g = card(groceries.name)
    await expect(g).toContainText('130.00')
    // Last month still reads against the 200 limit it had, not today's 300.
    await expect(g).toContainText('of $200.00')
    await expect(g).toContainText('65%')
    await expect(g).toContainText('$70.00 remaining')
    // The period reads as the month's first and last day, in words (#630).
    const day = (iso: string, year: boolean) =>
      new Date(`${iso}T00:00:00Z`).toLocaleString('en-US', { month: 'short', day: 'numeric', ...(year ? { year: 'numeric' } : {}), timeZone: 'UTC' })
    const first = ymd(-1, 1)
    const last = ymd(0, 0)
    await openBudget(page, groceries.name)
    await expect(drawer).toContainText(`${day(first, first.slice(0, 4) !== last.slice(0, 4))} – ${day(last, true)}`)
    await page.keyboard.press('Escape')
    // The weekly budget doesn't line up with a calendar month.
    await expect(page.getByRole('heading', { name: gas.name, exact: true })).toHaveCount(0)
    await expect(page.getByText(/1 weekly, annual or paused budget is only shown for the current period/)).toBeVisible()
    await expect(next).toBeEnabled()
    await testInfo.attach(`${testInfo.project.name}-budgets-last-month`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    await expectNoClipping(page, 'budgets last month')

    // Last month's figure opens exactly last month's rows.
    await openBudget(page, groceries.name)
    await drawer.getByRole('button', { name: `${groceries.name} budget transactions` }).click()
    const banner = page.getByRole('region', { name: 'Spending drill-down' })
    await expect(banner.getByTestId('spend-total')).toContainText('130.00')
    await expect(banner).toContainText('2 transactions')
    await expect(page.getByText('History Grocer today')).toHaveCount(0)

    // Budgets opens at the month it was left at (#1336). Two months back is an
    // empty one; "This month" returns.
    await page.goto('/budgets')
    await expect(monthButton).toHaveAccessibleName('Budget month: Last month')
    await previous.click()
    await expect(monthButton).toHaveAccessibleName(`Budget month: ${fullLabel(-2)}`)
    await expect(card(groceries.name)).toContainText('$0.00')
    await expect(card(groceries.name)).toContainText('$200.00 remaining')
    // The old "measured against the current limit" disclaimer is gone.
    await expect(page.getByText(/current limit/)).toHaveCount(0)
    await pickMonth('This month')
    await expect(monthButton).toHaveAccessibleName('Budget month: This month')
    await expect(card(groceries.name)).toContainText('40.00')
    await expect(card(gas.name)).toBeVisible()
    await testInfo.attach(`${testInfo.project.name}-budgets-this-month`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    await expectNoClipping(page, 'budgets this month')
  })
})
