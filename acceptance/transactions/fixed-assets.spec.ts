import { expect, test } from '@playwright/test'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, post, signin } from '../fixtures/state.mjs'

// #1243: mortgage principal is money into fixed assets and student loan
// principal is debt repaid. Both come off Net and are drawn in every cash flow
// chart, and a loan can be switched between the two. Synthetic amounts only.
test('principal flows into fixed assets or debt repayment across reports and Insights', async ({ page }, testInfo) => {
  const suite = `fixed-assets-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const shot = (name: string) => page.screenshot({ path: testInfo.outputPath(`${name}.png`), fullPage: true })
  try {
    const cookie = await signin(user.email, user.password)
    const today = new Date().toISOString().slice(0, 10)
    const categories = (await call(cookie, 'GET', '/categories')).data as Array<{ id: number; slug: string; name: string }>
    const categoryID = (name: string) => categories.find((category) => category.name === name)!.id
    const account = async (name: string, account_type: string, balance?: string) =>
      (await post(cookie, '/accounts', { name, institution_slug: 'manual', account_type, currency: 'USD', balance })).data.id as number
    const checking = await account('Everyday Checking', 'checking')
    const mortgage = await account('Home loan', 'loan', '-300000')
    const student = await account('Student loan', 'loan', '-20000')
    for (const [amount, description, category] of [
      ['8000', 'Salary', 'Income'],
      ['-3350', 'Mortgage payment', 'Rent/Mortgage'],
      ['-250', 'Student loan payment', 'Education'],
    ]) {
      await post(cookie, '/transactions', { account_id: checking, amount, description, transaction_date: today, source: 'csv', category_id: categoryID(category) })
    }
    await call(cookie, 'POST', `/accounts/${mortgage}/loan/payments`, { date: today, principal: '750', interest: '2100', escrow: '500' })
    await call(cookie, 'POST', `/accounts/${student}/loan/payments`, { date: today, principal: '200', interest: '50' })

    await signIn(page, user.email, user.password)
    await page.goto('/reports?tab=cash-flow')
    const report = page.getByRole('region', { name: 'Cash flow report' })
    await expect(report.getByRole('button', { name: 'Fixed assets $750.00, principal' })).toBeVisible()
    await expect(report.getByRole('button', { name: 'Debt repayment $200.00, principal' })).toBeVisible()
    const totals = report.getByLabel('Report totals')
    // Interest, escrow and the student loan's interest are spending; the rest
    // of both payments is not, and Net has no more in it than the bank does.
    await expect(totals).toContainText('$2,650.00')
    await expect(totals).toContainText('+$4,400.00')
    await expect(totals).toContainText('66.9%')
    await shot('sankey')
    await expectNoOverflow(page)

    await report.getByRole('button', { name: 'Fixed assets $750.00, principal' }).click()
    await report.getByLabel('Selection details').getByRole('button', { name: 'Transactions' }).click()
    const details = page.getByRole('dialog', { name: 'Fixed assets' })
    await expect(details).toContainText('Payment received')
    await expect(details).toContainText('$750.00')
    await expect(details).not.toContainText('Student loan')
    await details.getByRole('button', { name: 'Back to report' }).click()

    await report.getByRole('button', { name: 'Trend' }).click()
    await expect(report.getByRole('button', { name: /^Fixed assets .* \$750\.00$/ })).toBeVisible()
    await shot('trend')
    await expectNoOverflow(page)

    await page.goto('/insights')
    const card = page.getByRole('region', { name: 'Cash flow' })
    await expect(card.locator('dl')).toContainText('Fixed assets$750.00')
    await expect(card.locator('dl')).toContainText('Debt repayment$200.00')
    await shot('insights')
    await expectNoOverflow(page)

    // The student loan starts as debt by its name. Saying an asset is behind
    // it moves the same month's principal and leaves Net alone.
    await page.goto('/reports?tab=cash-flow')
    const net = await totals.innerText()
    await page.goto(`/accounts/${student}`)
    await page.getByRole('button', { name: 'Manage Student loan' }).click()
    await page.getByRole('menuitem', { name: 'Edit account' }).click()
    const form = page.getByRole('dialog')
    await expect(form.getByLabel('What the loan paid for')).toHaveValue('true')
    await form.getByLabel('What the loan paid for').selectOption('false')
    await shot('settings')
    await form.getByRole('button', { name: 'Save' }).click()
    await expect(form).toBeHidden()
    await page.goto('/reports?tab=cash-flow')
    await expect(report.getByRole('button', { name: 'Fixed assets $950.00, principal' })).toBeVisible()
    await expect(report.getByRole('button', { name: /^Debt repayment/ })).toHaveCount(0)
    expect((await totals.innerText()).match(/Net\n(.*)/)?.[1]).toBe(net.match(/Net\n(.*)/)?.[1])
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})
