import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { chooseCategory } from '../fixtures/categoryPicker.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'
import { closeTx, openTx, txAction } from '../fixtures/transactionRow.mjs'

// Daily Driver gate 1/3 journey (TX-02 + splits): a user splits one receipt
// across two categories and hides a one-off transaction. Spending on Insights
// must reflect both, and un-hiding must restore it. Throwaway user; runs under
// both desktop and mobile projects.

test.describe('split and hide journey', () => {
  test('split allocates across categories; hide removes from spending and is reversible', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `splithide-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const cats = await get(cookie, '/categories')
    const cat = (slug: string) => cats.data.find((x: { slug: string }) => x.slug === slug) as { id: number; name: string }
    const groceries = cat('groceries')
    const gas = cat('gas')
    const acct = (await post(cookie, '/accounts', {
      name: 'Split Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id
    const now = new Date()
    const today = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
    const tx = (description: string, amount: string, category_id?: number) =>
      post(cookie, '/transactions', { account_id: acct, amount, description, transaction_date: today, source: 'csv', category_id })
    await tx('QASPLIT Superstore', '-100.00', groceries.id)
    await tx('QASPLIT One-off gadget', '-40.00', gas.id)
    // A transfer-category move to savings: both legs are already out of spending.
    const savings = (await post(cookie, '/accounts', {
      name: 'Split Savings', institution_slug: 'manual', account_type: 'savings', currency: 'USD',
    })).data.id
    await tx('QASPLIT Move to savings', '-25.00', cat('transfer').id)
    await post(cookie, '/transactions', {
      account_id: savings, amount: '25.00', description: 'QASPLIT From checking', transaction_date: today,
      source: 'csv', category_id: cat('transfer').id,
    })

    await signIn(page, user.email, user.password)
    await page.goto('/transactions')
    await expect(page.getByText('QASPLIT Superstore').first()).toBeVisible()

    // Split $100 into $70 groceries + $30 gas.
    await txAction(page, 'QASPLIT Superstore', 'Split QASPLIT Superstore')
    const dlg = page.getByRole('dialog', { name: 'Split QASPLIT Superstore' })
    await expect(dlg).toBeVisible()
    // Over-allocating shows a formatted amount (#506).
    await dlg.getByLabel('Amount for part 2').fill('130.00')
    await expect(dlg.getByRole('status')).toHaveText('Over-allocated by $130.00.')
    await dlg.getByLabel('Amount for part 2').fill('')
    await expect(dlg.getByRole('status')).toContainText('every part needs a non-zero amount')
    await page.keyboard.press('Escape')
    await expect(dlg).toBeHidden()

    // A fresh split auto-fills the last part: one number is enough (#506).
    await txAction(page, 'QASPLIT Superstore', 'Split QASPLIT Superstore')
    await dlg.getByLabel('Amount for part 1').fill('70.00')
    await expect(dlg.getByLabel('Amount for part 2')).toHaveValue('30.00')
    await chooseCategory(dlg, 'Category for part 2', gas.name)
    await expect(dlg.getByRole('status')).toHaveText('Fully allocated.')
    await expect(dlg.getByRole('button', { name: 'Save split' })).toBeEnabled()
    await testInfo.attach(`${testInfo.project.name}-split-autofill`, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await dlg.getByRole('button', { name: 'Save split' }).click()
    await expect(dlg).toBeHidden()
    await closeTx(page)
    await expect(page.getByRole('button', { name: 'Edit split for QASPLIT Superstore' })).toBeVisible()

    let spend = await byCategory(cookie, now)
    expect(spend.groceries).toBe(70)
    expect(spend.gas).toBe(70) // 30 from split + 40 gadget

    // Hide the gadget: gone from spending, still in the ledger, reversible.
    await txAction(page, 'QASPLIT One-off gadget', 'Hide QASPLIT One-off gadget')
    await closeTx(page)
    await expect(page.locator('span:visible', { hasText: /^Hidden$/ }).first()).toBeVisible()
    await expect(page.getByText('QASPLIT One-off gadget').locator('visible=true').first()).toBeVisible()
    await expect.poll(async () => (await byCategory(cookie, now)).gas).toBe(30)

    await page.reload()
    await expect(page.locator('span:visible', { hasText: /^Hidden$/ }).first()).toBeVisible()

    await txAction(page, 'QASPLIT One-off gadget', 'Unhide QASPLIT One-off gadget')
    await expect.poll(async () => (await byCategory(cookie, now)).gas).toBe(70)
    await closeTx(page)
    await expect(page.locator('span:visible', { hasText: /^Hidden$/ })).toHaveCount(0)
    await expectNoOverflow(page)

    // #643: a transfer leg never counts in spending, so it offers no "Hide
    // from spending" (an ordinary row does).
    let drawer = await openTx(page, 'QASPLIT Move to savings')
    await expect(drawer.getByRole('button', { name: 'Delete QASPLIT Move to savings', exact: true })).toBeVisible()
    await expect(drawer.getByRole('button', { name: /^(Un)?hide /i })).toHaveCount(0)
    await testInfo.attach(`${testInfo.project.name}-transfer-leg-drawer`, { body: await page.screenshot(), contentType: 'image/png' })
    await page.keyboard.press('Escape')
    drawer = await openTx(page, 'QASPLIT One-off gadget')
    await expect(drawer.getByRole('button', { name: 'Hide QASPLIT One-off gadget', exact: true })).toBeVisible()
    await page.keyboard.press('Escape')
    // Bulk Hide skips the transfer leg: selecting only it offers no Hide.
    await page.getByRole('button', { name: 'Select', exact: true }).click()
    await page.getByRole('checkbox', { name: 'Select QASPLIT Move to savings' }).locator('visible=true').check()
    const bar = page.getByRole('region', { name: 'Bulk actions' })
    await expect(bar).toBeVisible()
    await expect(bar.getByRole('button', { name: /^hide$/i })).toHaveCount(0)
    await testInfo.attach(`${testInfo.project.name}-transfer-leg-bulk`, { body: await page.screenshot(), contentType: 'image/png' })
    // Spending is unchanged by the transfer: still only groceries + gas.
    spend = await byCategory(cookie, now)
    expect(spend.groceries).toBe(70)
    expect(spend.gas).toBe(70)
  })
})

async function byCategory(cookie: string, _now: Date) {
  const res = await get(cookie, '/dashboard/spend-by-category?period=current_month')
  const out: Record<string, number> = {}
  for (const c of res.data ?? []) out[c.name.toLowerCase()] = Math.abs(Number(c.amount))
  return out
}
