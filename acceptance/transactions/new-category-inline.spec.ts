import { expect, test, type Page } from '@playwright/test'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { createThrowawayUser } from '../fixtures/state.mjs'

// New category from the nested picker (#581/#959): on an uncategorised row the
// user opens the searchable picker, "+ New category", creates "Pet care" in
// the dialog, and only that row is filed under it. The rule form, Insights
// and Budgets picker see it without a reload. #849 waits for that row's
// successful PATCH before reading back, and proves a failed PATCH is not a
// successful save. Throwaway user; desktop and mobile projects.

test.describe('new category from a picker', () => {
  test('create a category while categorising a transaction after its delayed save resolves', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `new-category-inline-${testInfo.project.name}`, admin: true })
    const cookie = await apiSignin(user.email, user.password)
    const acct = (await api(cookie, 'POST', '/accounts', {
      name: 'Pet Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const now = new Date()
    const day = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
    const token = Math.random().toString(36).slice(2, 8)
    const petName = `Pet care ${token}`
    const label = 'QAPET VET CLINIC 0921'
    const createdTx = (await api(cookie, 'POST', '/transactions', {
      account_id: acct, amount: '-45.00', description: label, transaction_date: day, source: 'csv',
    })).data as { id: number }

    // Delay this row's PATCH until the test releases it, then let the real
    // server handle it. Tests wait for the successful response, never a sleep.
    let patchStartedResolve!: () => void
    const patchStarted = new Promise<void>((resolve) => { patchStartedResolve = resolve })
    let releasePatch!: () => void
    const patchGate = new Promise<void>((resolve) => { releasePatch = resolve })
    await page.route(`**/api/v1/transactions/${createdTx.id}`, async (route) => {
      if (route.request().method() !== 'PATCH') return route.continue()
      patchStartedResolve()
      await patchGate
      await route.continue()
    })

    await signIn(page, user.email, user.password)
    await page.goto('/transactions')
    const row = page.locator('tbody tr').filter({ hasText: label })
    const picker = row.getByRole('button', { name: `Category for ${label}`, exact: true }).locator('visible=true')
    await expect(picker).toContainText('Uncategorized')
    await picker.click()
    const search = page.getByRole('combobox', { name: 'Search categories' })
    await expect(search).toBeFocused()
    await search.fill('Pet')
    const rowList = page.getByRole('listbox', { name: `Category for ${label}` })
    await expect(rowList.getByRole('option').last()).toHaveText('+ New category')
    await rowList.getByRole('option', { name: '+ New category' }).click()

    const dlg = page.getByRole('dialog', { name: 'New category' })
    await expect(dlg).toBeVisible()
    await expect(dlg).toBeInViewport()
    await expect(dlg.getByLabel('Name')).toBeFocused()
    await expect(dlg.getByLabel('Name')).toHaveValue('Pet')
    await expect(dlg.getByRole('link', { name: 'Manage categories' })).toHaveAttribute('href', '/settings#categories')
    // The row didn't jump to a placeholder while the dialog is open.
    await expect(picker).toContainText('Uncategorized')

    // A taken name is refused inline, in a sentence.
    await dlg.getByLabel('Name').fill('groceries')
    await dlg.getByRole('button', { name: 'Create' }).click()
    await expect(dlg.getByRole('alert')).toContainText('“groceries” already exists. Pick a different name.')

    await dlg.getByLabel('Name').fill(petName)
    for (const name of ['Create', 'Cancel']) {
      const box = (await dlg.getByRole('button', { name }).boundingBox())!
      expect(box.height, `${name} target height`).toBeGreaterThanOrEqual(40)
    }
    await expectNoClipping(page, 'new category dialog')
    await testInfo.attach(`${testInfo.project.name}-new-category-dialog`, {
      body: await page.screenshot(), contentType: 'image/png',
    })

    let patchSettled = false
    const patchResponse = page.waitForResponse((res) =>
      res.url().includes(`/api/v1/transactions/${createdTx.id}`) && res.request().method() === 'PATCH',
    ).then((res) => {
      patchSettled = true
      return res
    })
    await dlg.getByRole('button', { name: 'Create' }).click()
    await patchStarted
    expect(patchSettled, 'the test has not read back before PATCH resolves').toBe(false)
    releasePatch()
    const saved = await patchResponse
    expect(saved.ok(), 'the transaction PATCH succeeds').toBe(true)
    if (!saved.ok()) throw new Error(`PATCH ${saved.status()} ${await saved.text()}`)
    await expect(dlg).toBeHidden()

    // The row is filed under it, and focus is back on its picker.
    await expect(picker).toContainText(petName)
    await expect(picker).toBeFocused()
    await testInfo.attach(`${testInfo.project.name}-row-categorised`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    const tx = (await api(cookie, 'GET', `/transactions?search=${encodeURIComponent('QAPET')}`)).data[0]
    expect(tx.id).toBe(createdTx.id)
    expect(tx.categorization_method).toBe('manual')

    // Same page, no reload: the rule form picker offers it nested/searchable.
    await row.getByRole('button', { name: `More actions for ${label}` }).locator('visible=true').click()
    await page.getByRole('menu').getByRole('menuitem', { name: `Create rule from ${label}` }).click()
    const ruleDlg = page.getByRole('dialog', { name: 'New rule' })
    const rulePicker = ruleDlg.getByRole('button', { name: 'Category', exact: true })
    await rulePicker.click()
    await page.getByRole('combobox', { name: 'Search categories' }).fill(petName)
    const ruleList = ruleDlg.getByRole('listbox', { name: 'Category' })
    await expect(ruleList.getByRole('option', { name: petName, exact: true })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(rulePicker).toBeFocused()
    await expect(ruleDlg).toBeVisible()
    await rulePicker.click()
    await ruleList.getByRole('option', { name: petName, exact: true }).click()
    await expect(rulePicker).toContainText(petName)
    await ruleDlg.getByRole('button', { name: 'Cancel' }).click()

    // Insights spending lists it with the row's amount.
    await page.goto('/insights')
    const band = page.locator('section', { hasText: 'Spending by category' }).first()
    await expect(band.getByRole('listitem').filter({ hasText: petName }).first()).toContainText('45.00')

    // The Budgets form offers it in the shared picker, with + New category at the end.
    await page.goto('/budgets')
    await page.getByRole('button', { name: /New budget/ }).first().click()
    const budgetDlg = page.getByRole('dialog', { name: 'New budget' })
    const budgetPicker = budgetDlg.getByRole('button', { name: 'Category', exact: true })
    await budgetPicker.click()
    await page.getByRole('combobox', { name: 'Search categories' }).fill(petName)
    const budgetList = budgetDlg.getByRole('listbox', { name: 'Category' })
    await expect(budgetList.getByRole('option', { name: petName, exact: true })).toBeVisible()
    await expect(budgetList.getByRole('option', { name: '+ New category' })).toHaveCount(1)
    await page.keyboard.press('Escape')
    await expect(budgetPicker).toBeFocused()
    await budgetDlg.getByRole('button', { name: 'Cancel' }).click()
  })

  test('a failed transaction save is not treated as a saved category (#849)', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `new-category-inline-fail-${testInfo.project.name}`, admin: true })
    const cookie = await apiSignin(user.email, user.password)
    const acct = (await api(cookie, 'POST', '/accounts', {
      name: 'Pet Fail Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const now = new Date()
    const day = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
    const petFail = `Pet fail ${Math.random().toString(36).slice(2, 8)}`
    const label = 'QAPETFAIL CLINIC 0921'
    const createdTx = (await api(cookie, 'POST', '/transactions', {
      account_id: acct, amount: '-45.00', description: label, transaction_date: day, source: 'csv',
    })).data as { id: number }

    await page.route(`**/api/v1/transactions/${createdTx.id}`, async (route) => {
      if (route.request().method() !== 'PATCH') return route.continue()
      await route.fulfill({
        status: 500, contentType: 'application/json',
        body: JSON.stringify({ error: 'Could not categorize that transaction.', code: 'BROKEN' }),
      })
    })

    await signIn(page, user.email, user.password)
    await page.goto('/transactions')
    const row = page.locator('tbody tr').filter({ hasText: label })
    const picker = row.getByRole('button', { name: `Category for ${label}`, exact: true }).locator('visible=true')
    await picker.click()
    await page.getByRole('combobox', { name: 'Search categories' }).fill(petFail)
    await page.getByRole('listbox', { name: `Category for ${label}` }).getByRole('option', { name: '+ New category' }).click()
    const dlg = page.getByRole('dialog', { name: 'New category' })
    await expect(dlg.getByLabel('Name')).toHaveValue(petFail)
    const failed = page.waitForResponse((res) =>
      res.url().includes(`/api/v1/transactions/${createdTx.id}`) && res.request().method() === 'PATCH',
    )
    await dlg.getByRole('button', { name: 'Create' }).click()
    expect((await failed).status()).toBe(500)
    await expect(dlg).toBeHidden()
    await expect(picker).toContainText('Uncategorized')
    await expect(page.getByText('Could not categorize that transaction.')).toBeVisible()

    const tx = (await api(cookie, 'GET', `/transactions?search=${encodeURIComponent('QAPETFAIL')}`)).data[0]
    expect(tx.id).toBe(createdTx.id)
    expect(tx.category_id ?? null).toBeNull()
    expect(tx.categorization_method ?? null).toBeNull()
    await testInfo.attach(`${testInfo.project.name}-failed-save`, {
      body: await page.screenshot(), contentType: 'image/png',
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
