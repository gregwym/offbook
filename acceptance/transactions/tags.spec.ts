import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'
import { closeTx, openTx, txAction, txRow } from '../fixtures/transactionRow.mjs'

// TX-01 tags (#544): a user tags two trip expenses (the second in a different
// case, which reuses the first spelling), then finds them again from a tag
// chip and the Tag filter. Tags are metadata only: spending must not move.
// Throwaway user; runs under both desktop and mobile projects.

test.describe('tags journey', () => {
  test('tag rows, reuse the spelling, filter by tag; spending unchanged', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `tags-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const cats = await get(cookie, '/categories')
    const groceries = cats.data.find((x: { slug: string }) => x.slug === 'groceries') as { id: number }
    const acct = (await post(cookie, '/accounts', {
      name: 'Tags Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id
    const now = new Date()
    const day = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
    const tx = (description: string, amount: string) =>
      post(cookie, '/transactions', { account_id: acct, amount, description, transaction_date: day, source: 'csv', category_id: groceries.id })
    await tx('QATAG Hotel Roma', '-210.00')
    await tx('QATAG Trattoria', '-64.50')
    await tx('QATAG Corner grocer', '-25.25')
    const spendBefore = await spending(cookie)

    await signIn(page, user.email, user.password)
    await page.goto('/transactions')
    await expect(page.getByText('QATAG Corner grocer').first()).toBeVisible()

    // An untagged row is compact, so several fit on one screen; the category
    // stays one tap away and the rest is in the drawer (#554, #563).
    const vp = page.viewportSize()!
    const mobile = vp.width < 768
    const grocer = 'QATAG Corner grocer'
    const row = txRow(page, grocer)
    await expect(row.getByRole('button', { name: `Open ${grocer}` })).toBeInViewport()
    await expect(row.getByRole('button', { name: `Category for ${grocer}` })).toBeVisible()
    expect((await row.boundingBox())!.height, 'transaction row height').toBeLessThanOrEqual(mobile ? 120 : 64)
    await testInfo.attach(`${testInfo.project.name}-compact-rows`, { body: await page.screenshot(), contentType: 'image/png' })
    const drawer = await openTx(page, grocer)
    for (const name of ['Edit details for', 'Split', 'Create rule from', 'Hide', 'Delete']) {
      await expect(drawer.getByRole('button', { name: `${name} ${grocer}`, exact: true })).toBeVisible()
    }
    await testInfo.attach(`${testInfo.project.name}-drawer`, { body: await page.screenshot(), contentType: 'image/png' })
    await page.keyboard.press('Escape')
    await expect(drawer).toBeHidden()
    await expect(row.getByRole('button', { name: `Open ${grocer}` })).toBeFocused()

    // First tag: typed and added while editing the details.
    await txAction(page, 'QATAG Hotel Roma', 'Edit details for QATAG Hotel Roma')
    const dlg = page.getByRole('dialog', { name: 'Edit details' })
    await dlg.getByLabel('New tag').fill('Rome trip')
    await dlg.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(dlg.getByRole('list', { name: 'Current tags' })).toContainText('Rome trip')
    await testInfo.attach(`${testInfo.project.name}-tag-editor`, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await dlg.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(dlg).toBeHidden()
    await closeTx(page)
    await expect(page.getByRole('button', { name: 'Show transactions tagged Rome trip' })).toHaveCount(1)

    // Second tag in another case: typed then saved directly; the server
    // keeps the user's existing spelling, so there is still one tag.
    await txAction(page, 'QATAG Trattoria', 'Edit details for QATAG Trattoria')
    await expect(dlg.getByRole('button', { name: 'Add tag Rome trip' })).toBeVisible()
    await dlg.getByLabel('New tag').fill('rome TRIP')
    await dlg.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(dlg).toBeHidden()
    await closeTx(page)
    await expect(page.getByRole('button', { name: 'Show transactions tagged Rome trip' })).toHaveCount(2)
    const tags = await get(cookie, '/transactions/tags')
    expect(tags.data).toEqual([{ name: 'Rome trip', count: 2 }])

    // Tag chip -> filtered list with the Tag filter set.
    await page.getByRole('button', { name: 'Show transactions tagged Rome trip' }).first().click()
    await expect(page.getByText('QATAG Corner grocer').locator('visible=true')).toHaveCount(0)
    await expect(page.getByText('QATAG Hotel Roma').locator('visible=true').first()).toBeVisible()
    await expect(page.getByText('QATAG Trattoria').locator('visible=true').first()).toBeVisible()
    // A chip shows the active filter, and the list still starts on the first
    // screen (#554); the filters agree.
    const chip = page.getByRole('button', { name: 'Remove filter Tag: Rome trip' })
    await expect(chip).toBeInViewport()
    expect((await txRow(page, 'QATAG Trattoria').boundingBox())!.y, 'first row starts on the first screen').toBeLessThan(vp.height)
    await page.getByRole('button', { name: 'Filters · 1' }).click()
    const tagFilter = page.getByRole('dialog', { name: 'Filters' }).getByRole('combobox', { name: /^Tag/ })
    await expect(tagFilter).toHaveValue('Rome trip')
    await expect(tagFilter.locator('option', { hasText: 'Rome trip (2)' })).toHaveCount(1)
    await page.keyboard.press('Escape')
    await testInfo.attach(`${testInfo.project.name}-tag-filtered`, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await expectNoOverflow(page)

    // Clearing the filter brings everything back; spending never moved.
    await chip.click()
    await expect(page.getByText('QATAG Corner grocer').locator('visible=true').first()).toBeVisible()
    expect(await spending(cookie)).toBe(spendBefore)
  })
})

async function spending(cookie: string) {
  const res = await get(cookie, '/dashboard/spend-by-category?period=current_month')
  let total = 0
  for (const c of res.data ?? []) total += Math.abs(Number(c.amount))
  return total.toFixed(2)
}
