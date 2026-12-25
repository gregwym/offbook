import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { chooseCategory } from '../fixtures/categoryPicker.mjs'
import { budgetRow, openBudget } from '../fixtures/budget.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'

// Rollover budget journey (#508, Monarch BUD-01): a rollover budget created
// with a starting balance carries it in immediately (available = limit +
// start), the card explains where the extra came from, the value round-trips
// through Edit, and turning rollover off drops back to the plain limit.
// Throwaway user; runs under desktop and mobile projects.

test.describe('rollover budget journey', () => {
  test('starting balance carries in, edit round-trips, rollover off', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `rollover-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const cats = await get(cookie, '/categories')
    const dining = cats.data.find((x: { slug: string }) => x.slug === 'food-and-dining') as { id: number; name: string }
    if (!dining) throw new Error('category food-and-dining missing')
    const acct = (await post(cookie, '/accounts', {
      name: 'Rollover Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id
    const now = new Date()
    const day1 = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
    await post(cookie, '/transactions', {
      account_id: acct, amount: '-150.00', description: 'QA Bistro', transaction_date: day1, source: 'csv', category_id: dining.id,
    })

    await signIn(page, user.email, user.password)
    await page.goto('/budgets')
    await expect(page.getByRole('heading', { name: 'Budgets', exact: true })).toBeVisible()

    await page.getByRole('button', { name: 'New budget' }).click()
    await chooseCategory(page.getByRole('dialog', { name: 'New budget' }), 'Category', dining.name)
    await page.getByLabel('Amount').fill('200.00')
    // The starting balance only appears once rollover is on.
    await expect(page.getByRole('textbox', { name: 'Starting balance' })).toHaveCount(0)
    await page.getByRole('checkbox', { name: /Roll unspent balance/ }).check()
    const start = page.getByRole('textbox', { name: 'Starting balance' })
    await expect(start).toBeVisible()
    await expectNoOverflow(page)
    await start.fill('-5')
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(page.getByText('Enter a starting balance of 0 or more')).toBeVisible()
    await start.fill('40.00')
    await page.getByRole('button', { name: 'Create', exact: true }).click()

    const card = budgetRow(page, dining.name)
    // 150 of (200 + 40) = 62.5%, 90 remaining.
    await expect(card).toContainText('240.00')
    await expect(card).toContainText('Includes $40.00 rolled over')
    await expect(card).toContainText('63%')
    await expect(card).toContainText('$90.00 remaining')
    await expectNoOverflow(page)

    // Edit shows the saved value without NUMERIC padding.
    const drawer = await openBudget(page, dining.name)
    await expect(drawer).toContainText('Starting balance plus unspent from earlier periods')
    const edit = `Edit ${dining.name} budget`
    await drawer.getByRole('button', { name: edit }).click()
    await expect(page.getByRole('textbox', { name: 'Starting balance' })).toHaveValue('40')
    await page.getByRole('checkbox', { name: /Roll unspent balance/ }).uncheck()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(card).not.toContainText('rolled over')
    await expect(card).toContainText('$50.00 remaining')
    await expect(card).toContainText('75%')

    // Re-enabling restores the kept starting balance; persists on reload.
    await (await openBudget(page, dining.name)).getByRole('button', { name: edit }).click()
    await page.getByRole('checkbox', { name: /Roll unspent balance/ }).check()
    await expect(page.getByRole('textbox', { name: 'Starting balance' })).toHaveValue('40')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(card).toContainText('$90.00 remaining')
    await page.reload()
    await expect(card).toContainText('Includes $40.00 rolled over')
    await expect(card).toContainText('$90.00 remaining')
    await expectNoOverflow(page)

    // Insights says the same (#613): spent of available, not of the bare
    // limit, with the rollover named.
    await page.goto('/insights')
    const band = page.getByRole('region', { name: 'Budgets', exact: true })
    const row = band.getByRole('listitem').filter({ hasText: dining.name })
    await expect(row).toContainText(/150\.00.*\/.*240\.00/)
    await expect(row).not.toContainText(/\/\s*200\.00/)
    await expect(row).toContainText(/includes \$40\.00.*rolled over/)
    await band.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-insights-budget-rollover`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    await expectNoOverflow(page)
  })
})
