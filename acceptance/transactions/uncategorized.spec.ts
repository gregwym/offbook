import { expect, test, type Page } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { chooseCategory } from '../fixtures/categoryPicker.mjs'
import { createThrowawayUser, post, signin } from '../fixtures/state.mjs'

// Transactions nobody is sure about (ADR 0043). Organize on the Transactions
// page says how many are left, and every category picked in the list takes one
// off. Throwaway users and synthetic rows, on desktop and phone.

test('Organize counts what has no category and follows every change', async ({ page }, testInfo) => {
  await seed(page, `uncategorized-${testInfo.project.name}`, ['Open Coffee', 'Open Grocer', 'Open Fuel'])
  await page.goto('/transactions')
  await showAllTime(page)
  const organize = (count: string) => page.getByRole('button', { name: 'Organize transactions' + count, exact: true })
  await expect(organize(' · 3')).toBeVisible()
  await expectNoOverflow(page)
  await testInfo.attach(`${testInfo.project.name}-count`, { body: await page.screenshot(), contentType: 'image/png' })

  await chooseCategory(page, 'Category for Open Coffee', 'Groceries')
  await expect(organize(' · 2')).toBeVisible()

  await page.getByRole('button', { name: 'Select', exact: true }).click()
  await page.getByLabel('Select Open Grocer').check()
  await page.getByLabel('Select Open Fuel').check()
  await chooseCategory(page.getByRole('region', { name: 'Bulk actions' }), 'Set category for selected', 'Shopping')
  await expect(page.getByRole('status')).toContainText('2 transactions moved to Shopping')
  await expect(organize('')).toBeVisible()
  await expectNoOverflow(page)

  await page.getByRole('status').getByRole('button', { name: 'Undo' }).click()
  await expect(organize(' · 2')).toBeVisible()
  await page.reload()
  await expect(organize(' · 2')).toBeVisible()
})

// #708: the change that empties page 2 leaves the owner on a real page of the
// 50 that still match, not on an empty one without a Prev button. Each row is a
// merchant of its own: one with only another number would be filed along.
test('filing the only row on page 2 shows the remaining 50', async ({ page }, testInfo) => {
  await seed(page, `last-page-${testInfo.project.name}`, Array.from({ length: 51 }, (_, i) => `Paged Row ${String.fromCharCode(65 + Math.floor(i / 26), 65 + i % 26)}`))
  await page.goto('/transactions')
  await showAllTime(page)
  await page.getByRole('button', { name: 'Filters', exact: true }).click()
  const filters = page.getByRole('dialog', { name: 'Filters' })
  await chooseCategory(filters, 'Category', 'Uncategorized')
  await filters.getByRole('button', { name: 'Show 51 transactions' }).click()
  await expect(page.getByText('51 transactions', { exact: true })).toBeVisible()
  const pager = page.getByRole('navigation', { name: 'Pagination' })
  await pager.getByRole('button', { name: 'Next' }).click()
  await expect(pager).toContainText('Page 2 / 2')
  const pick = page.getByRole('checkbox', { name: /^Select Paged Row [A-Z]+$/ })
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  await expect(pick).toHaveCount(1)
  await pick.check()
  await chooseCategory(page.getByRole('region', { name: 'Bulk actions' }), 'Set category for selected', 'Shopping')

  await expect(page.getByText('50 transactions', { exact: true })).toBeVisible()
  await expect(pick).toHaveCount(0)
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  await expect(pick).toHaveCount(50)
  // 50 fit on one page: no pager (#702), and we are on that page.
  await expect(pager).toHaveCount(0)
  await expectNoOverflow(page)
  await page.getByRole('status').getByRole('button', { name: 'Undo' }).click()
  await expect(page.getByText('51 transactions', { exact: true })).toBeVisible()
})

async function showAllTime(page: Page) {
  await page.getByRole('button', { name: /^Transaction period: / }).click()
  await page.getByRole('dialog', { name: 'Transaction period' }).getByRole('button', { name: 'All time', exact: true }).click()
}

async function seed(page: Page, suite: string, names: string[]) {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite })
  const cookie = await signin(user.email, user.password)
  const acct = await post(cookie, '/accounts', {
    name: 'Open Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })
  for (const [i, description] of names.entries()) {
    await post(cookie, '/transactions', {
      account_id: acct.data.id, amount: `-${12 + i}.34`, description,
      transaction_date: `2026-09-${String(1 + (i % 28)).padStart(2, '0')}`, source: 'csv',
    })
  }
  await signIn(page, user.email, user.password)
}
