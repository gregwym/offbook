import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { chooseCategory } from '../fixtures/categoryPicker.mjs'
import { budgetRow } from '../fixtures/budget.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// Delete or merge your own category (#575): "Coffee" (2 transactions, a
// rule, a 50.00 budget) is merged into "Cafes" (1 transaction, a 30.00
// budget) from Settings. The delete panel shows what uses Coffee and refuses
// to go on until a destination is picked. Afterwards Insights shows Cafes
// with all 27.50, the Cafes budget is 80.00 with 27.50 spent, and Coffee is
// gone from every picker. Cafes is then deleted to Uncategorized. Throwaway
// user; runs under both the desktop and the narrow mobile project.

test.describe('delete and merge categories', () => {
  test('merge Coffee into Cafes, then delete Cafes', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `delete-merge-categories-${testInfo.project.name}`, admin: true })
    const cookie = await signin(user.email, user.password)
    const acct = (await call(cookie, 'POST', '/accounts', {
      name: 'Merge Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const token = Math.random().toString(36).slice(2, 8)
    const coffeeName = `Coffee ${token}`
    const cafesName = `Cafes ${token}`
    const coffee = (await call(cookie, 'POST', '/categories', { name: coffeeName })).data.id as number
    const cafes = (await call(cookie, 'POST', '/categories', { name: cafesName })).data.id as number
    const now = new Date()
    // Stay within the current month and not after today, so the journey holds on the first days of a month.
    const day = (n: number) =>
      `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-${String(Math.min(n, now.getUTCDate())).padStart(2, '0')}`
    const rows: [string, string, number][] = [
      ['Mergecafe Latte', '-4.50', coffee], ['Mergecafe Beans', '-18.00', coffee], ['Mergecafe Croissant', '-5.00', cafes],
    ]
    for (const [i, [description, amount, category_id]] of rows.entries()) {
      await call(cookie, 'POST', '/transactions', {
        account_id: acct, amount, description, transaction_date: day(i + 1), source: 'csv', category_id,
      })
    }
    await call(cookie, 'POST', '/categorization-rules', { pattern: 'MERGECAFE', match_type: 'contains', category_id: coffee })
    await call(cookie, 'POST', '/budgets', { category_id: coffee, period: 'monthly', amount: '50.00' })
    await call(cookie, 'POST', '/budgets', { category_id: cafes, period: 'monthly', amount: '30.00' })

    await signIn(page, user.email, user.password)
    await page.goto('/settings/categories')
    const section = page.getByRole('region', { name: 'Categories' })
    const openDelete = async (name: string) => {
      await section.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      await page.getByRole('button', { name: `Delete or merge ${name}` }).click()
      return page.getByRole('dialog', { name: `Delete “${name}”` })
    }
    const panel = await openDelete(coffeeName)
    await expect(panel).toContainText('Used by 2 transactions, 1 rule and 1 budget.')

    // No destination yet: nothing happens but an inline prompt.
    await panel.getByRole('button', { name: `Delete “${coffeeName}”` }).click()
    await expect(panel.getByRole('alert')).toContainText('Choose where to move what uses this category.')
    await testInfo.attach(`${testInfo.project.name}-delete-needs-destination`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    await chooseCategory(panel, 'Move everything to', cafesName)
    await expect(panel).toContainText(`Everything moves to “${cafesName}”, which merges the two.`)
    await expect(panel).toContainText(`If “${cafesName}” already has a budget for the same period, the two amounts are added together.`)
    const merge = panel.getByRole('button', { name: `Merge into “${cafesName}”` })
    expect((await merge.boundingBox())!.height, 'Merge target height').toBeGreaterThanOrEqual(40)
    await expectNoClipping(page, 'settings delete category panel')
    await testInfo.attach(`${testInfo.project.name}-merge-confirm`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    await merge.click()
    await expect(section.getByRole('status')).toContainText(`Merged “${coffeeName}” into “${cafesName}”`)
    await expect(section.getByRole('button', { name: `Edit ${coffeeName}` })).toHaveCount(0)
    await expect(section.getByRole('listitem').filter({ hasText: cafesName })).toBeVisible()
    await testInfo.attach(`${testInfo.project.name}-merged`, {
      body: await section.screenshot(), contentType: 'image/png',
    })

    // Insights spending: all three rows under Cafes.
    await page.goto('/insights')
    const band = page.getByRole('region', { name: 'Spending', exact: true })
    await expect(band.getByRole('listitem').filter({ hasText: cafesName }).first()).toContainText('27.50')
    await expect(band.getByRole('listitem').filter({ hasText: coffeeName })).toHaveCount(0)

    // Budgets: Coffee's 50.00 folded into Cafes' 30.00.
    await page.goto('/budgets')
    const card = budgetRow(page, cafesName)
    await expect(card).toContainText('27.50')
    await expect(card).toContainText('80.00')
    await expect(page.getByRole('heading', { name: coffeeName, exact: true })).toHaveCount(0)
    await testInfo.attach(`${testInfo.project.name}-budgets-after-merge`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    // The API agrees: the rule now sets Cafes, and Coffee is gone.
    const rules = await call(cookie, 'GET', '/categorization-rules')
    expect(rules.data.map((r: { category_id: number }) => r.category_id)).toEqual([cafes])
    const cats = await call(cookie, 'GET', '/categories')
    expect(cats.data.some((c: { id: number }) => c.id === coffee)).toBe(false)

    // Delete Cafes to Uncategorized.
    await page.goto('/settings/categories')
    const panel2 = await openDelete(cafesName)
    await expect(panel2).toContainText('Used by 3 transactions, 1 rule and 1 budget.')
    await chooseCategory(panel2, 'Move everything to', 'Uncategorized')
    await expect(panel2).toContainText(`Budgets for “${cafesName}” are removed.`)
    await panel2.getByRole('button', { name: `Delete “${cafesName}”` }).click()
    await expect(section.getByRole('status')).toContainText(`Deleted “${cafesName}” and moved 3 transactions`)
    await expect(section.getByRole('button', { name: `Edit ${cafesName}` })).toHaveCount(0)
    await expect(section.getByRole('listitem').filter({ hasText: cafesName })).toHaveCount(0)
    await expectNoClipping(page, 'settings categories after delete')
    await testInfo.attach(`${testInfo.project.name}-deleted`, {
      body: await section.screenshot(), contentType: 'image/png',
    })

    const uncategorized = await call(cookie, 'GET', '/transactions?category_id=null&search=Mergecafe')
    expect(uncategorized.total).toBe(3)
  })
})
