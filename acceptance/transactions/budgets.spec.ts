import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { chooseCategory } from '../fixtures/categoryPicker.mjs'
import { budgetRow } from '../fixtures/budget.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'

// Daily Driver gate 1 journey: monthly budget created through the UI reflects
// real category spending (refunds net, Transfer-category moves excluded),
// flags an overspent envelope, and survives reload. Throwaway user; runs
// under both desktop and mobile projects.

test.describe('budgets journey', () => {
  test('create budgets, see actuals, over-budget flag, persists', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `budgets-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const cats = await get(cookie, '/categories')
    const cat = (slug: string) => {
      const c = cats.data.find((x: { slug: string }) => x.slug === slug)
      if (!c) throw new Error(`category ${slug} missing`)
      return c as { id: number; name: string }
    }
    const mk = (name: string) =>
      post(cookie, '/accounts', { name, institution_slug: 'manual', account_type: 'checking', currency: 'USD' })
    const a = (await mk('Budget Checking')).data.id
    const b = (await mk('Budget Savings')).data.id

    const now = new Date()
    const day = (n: number) =>
      `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-${String(n).padStart(2, '0')}`
    const tx = (account_id: number, amount: string, description: string, d: number, category_id?: number) =>
      post(cookie, '/transactions', {
        account_id, amount, description, transaction_date: day(d), source: 'csv', category_id,
      })
    const groceries = cat('groceries')
    const gas = cat('gas')
    await tx(a, '-150.00', 'QA Grocer', 1, groceries.id)
    await tx(a, '30.00', 'QA Grocer refund', 1, groceries.id)
    await tx(a, '-60.00', 'QA Gas station', 1, gas.id)
    await tx(a, '-500.00', 'QA Move out', 1, cat('transfer').id)
    await tx(b, '500.00', 'QA Move in', 1, cat('transfer').id)

    await signIn(page, user.email, user.password)
    await page.goto('/budgets')
    await expect(page.getByRole('heading', { name: 'Budgets', exact: true })).toBeVisible()

    const create = async (name: string, amount: string) => {
      await page.getByRole('button', { name: 'New budget' }).click()
      await chooseCategory(page.getByRole('dialog', { name: 'New budget' }), 'Category', name)
      await page.getByLabel('Amount').fill(amount)
      await page.getByRole('button', { name: 'Create', exact: true }).click()
    }

    // Validation: submitting with no category keeps the dialog open with a message.
    await page.getByRole('button', { name: 'New budget' }).click()
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(page.getByText('Pick a category.')).toBeVisible()
    await page.getByRole('button', { name: 'Cancel' }).click()

    await create(groceries.name, '200.00')
    await create(gas.name, '50.00')

    const card = (name: string) => budgetRow(page, name)
    // Groceries: 150 - 30 refund = 120 of 200, 60%, 80 remaining; transfer not counted.
    const g = card(groceries.name)
    await expect(g).toContainText('120.00')
    await expect(g).toContainText('200.00')
    await expect(g).toContainText('60% used')
    await expect(g).toContainText('80.00')
    await expect(g).not.toContainText('over')
    // Gas: 60 of 50 -> 120% of the budget used, 10.00 (20%) over (#706).
    const p = card(gas.name)
    await expect(p).toContainText('60.00')
    await expect(p).toContainText('120% used')
    await expect(p).not.toContainText('120% over')
    await expect(p).toContainText('$10.00 over budget')
    await expect(p).not.toContainText('-10.00')

    await page.reload()
    await expect(card(groceries.name)).toContainText('120.00')
    await expect(card(gas.name)).toContainText('120% used')
    await expectNoOverflow(page)
  })
})
