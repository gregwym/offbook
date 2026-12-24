import { expect, test, type Page } from '@playwright/test'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { chooseCategory } from '../fixtures/categoryPicker.mjs'
import { createThrowawayUser } from '../fixtures/state.mjs'

// Custom categories (#573): in Settings a user adds "Coffee" under Food &
// Dining, sees a duplicate name refused inline, files two transactions under
// it from the Transactions bulk bar, finds it in Insights spending, then
// renames it and sees the new name everywhere. Throwaway user; runs under
// both the desktop and the narrow mobile project.

test.describe('custom categories', () => {
  test('add, use and rename your own category', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `custom-categories-${testInfo.project.name}`, admin: true })
    const cookie = await apiSignin(user.email, user.password)
    const acct = (await api(cookie, 'POST', '/accounts', {
      name: 'Cat Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const now = new Date()
    const day = (n: number) =>
      `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-${String(n).padStart(2, '0')}`
    for (const [i, [d, amt]] of [['Catcafe Latte', '-4.50'], ['Catcafe Beans', '-18.00']].entries()) {
      await api(cookie, 'POST', '/transactions', {
        account_id: acct, amount: amt, description: d, transaction_date: day(i + 1), source: 'csv',
      })
    }

    await signIn(page, user.email, user.password)
    const token = Math.random().toString(36).slice(2, 8)
    const coffee = `Coffee ${token}`
    const renamed = `Coffee shops ${token}`
    await page.goto('/settings/categories')
    const section = page.getByRole('region', { name: 'Categories' })
    await expect(section.getByRole('list', { name: 'Categories' })).toBeVisible()
    await section.getByRole('button', { name: 'New category' }).click()
    const adding = page.getByRole('dialog', { name: 'New category' })
    await adding.getByLabel('Name').fill(coffee)
    await adding.getByLabel('Group under (optional)').selectOption({ label: 'Food & Dining' })
    const add = adding.getByRole('button', { name: 'Create' })
    expect((await add.boundingBox())!.height, 'Add target height').toBeGreaterThanOrEqual(40)
    await add.click()
    await expect(section.getByRole('status')).toContainText(`Added “${coffee}”`)
    const food = section.getByRole('list', { name: 'Food & Dining' })
    await expect(food.getByRole('listitem').filter({ hasText: coffee })).toBeVisible()
    await expectNoClipping(page, 'settings categories')
    await testInfo.attach(`${testInfo.project.name}-category-added`, {
      body: await section.screenshot(), contentType: 'image/png',
    })

    // A name that already exists (any case, built-in included) is refused inline.
    await section.getByRole('button', { name: 'New category' }).click()
    await adding.getByLabel('Name').fill('groceries')
    await add.click()
    await expect(adding.getByRole('alert')).toContainText('“groceries” already exists. Pick a different name.')
    await expect(adding.getByLabel('Name')).toHaveValue('groceries')
    await testInfo.attach(`${testInfo.project.name}-category-duplicate`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    // The new category is in the Transactions picker straight away.
    await page.goto('/transactions')
    await page.getByLabel('Search').fill('Catcafe')
    await expect(page.getByText('Catcafe Latte').filter({ visible: true }).first()).toBeVisible()
    await page.getByLabel('Select all transactions on this page').check()
    const bar = page.getByRole('region', { name: 'Bulk actions' })
    await chooseCategory(bar, 'Set category for selected', 'Food & Dining / ' + coffee, coffee)
    await expect(page.getByRole('status').filter({ hasText: `moved to ${coffee}` })).toContainText(`2 transactions moved to ${coffee}.`)

    // Insights spending groups them under it.
    await page.goto('/insights')
    const band = page.getByRole('region', { name: 'Spending', exact: true })
    await expect(band.getByRole('listitem').filter({ hasText: coffee }).first()).toContainText('22.50')

    // Rename keeps the category and its transactions. Settings opens with
    // groups collapsed, so expand its parent first.
    await page.goto('/settings/categories')
    await section.getByRole('button', { name: 'Expand Food & Dining' }).click()
    await food.getByRole('button', { name: `Edit ${coffee}`, exact: true }).click()
    const editing = page.getByRole('dialog', { name: `Edit ${coffee}` })
    await editing.getByLabel('Name').fill(renamed)
    await editing.getByRole('button', { name: 'Save' }).click()
    await expect(section.getByRole('status')).toContainText(`Renamed to “${renamed}”`)
    await expect(food.getByRole('listitem').filter({ hasText: renamed })).toBeVisible()
    await expectNoClipping(page, 'settings categories after rename')
    await testInfo.attach(`${testInfo.project.name}-category-renamed`, {
      body: await section.screenshot(), contentType: 'image/png',
    })
    await page.goto('/insights')
    await expect(band.getByRole('listitem').filter({ hasText: renamed }).first()).toContainText('22.50')
    await testInfo.attach(`${testInfo.project.name}-insights-renamed`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
  })
})

async function apiSignin(email: string, password: string) {
  const res = await fetch(`${acceptanceAPIURL()}/auth/signin`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ email, password }),
  })
  if (!res.ok) throw new Error(`signin ${res.status}`)
  return res.headers.get('set-cookie')!.split(';')[0]
}

async function api(cookie: string, method: string, path: string, body?: unknown) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, {
    method, headers: { 'content-type': 'application/json', cookie }, body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`${path} ${res.status} ${await res.text()}`)
  return res.json()
}

async function signIn(page: Page, email: string, password: string) {
  await page.goto('/signin')
  await page.getByLabel(/email/i).fill(email)
  await page.getByLabel(/password/i).fill(password)
  await page.getByRole('button', { name: /sign in/i }).click()
  await page.waitForURL(/\/insights|\/h\/insights|\/accounts/)
}
