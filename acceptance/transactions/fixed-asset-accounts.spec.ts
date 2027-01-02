import { expect, test } from '@playwright/test'
import { accountAction } from '../fixtures/accountRow.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { createThrowawayUser, deleteThrowawayUsers, get, post, signin } from '../fixtures/state.mjs'

// #1243 batch 2: a home is a fixed asset account with an owner-entered value,
// a loan points at it, the asset page shows equity and its value curve, and
// Asset allocation moves the linked loan out of Cash into Fixed assets without
// changing net worth. Synthetic amounts only; desktop and 390px mobile.
test('add a fixed asset, update its past value, link a loan and read equity and allocation', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'mobile-chromium') await page.setViewportSize({ width: 390, height: 844 })
  const suite = `fixed-asset-accounts-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const shot = async (name: string) => {
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath(`${name}.png`), fullPage: true })
  }
  try {
    const cookie = await signin(user.email, user.password)
    const checkingID = (await post(cookie, '/accounts', {
      name: 'Everyday Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD', balance: '10000',
    })).data.id as number
    const mortgageID = (await post(cookie, '/accounts', {
      name: 'Home loan', institution_slug: 'manual', account_type: 'loan', currency: 'USD', balance: '-300000',
    })).data.id as number
    expect(checkingID).toBeGreaterThan(0)

    await signIn(page, user.email, user.password)

    // With no fixed asset added, the loan's setting has exactly the two choices.
    await page.goto(`/accounts/${mortgageID}`)
    await page.getByRole('button', { name: 'Manage Home loan', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Edit account' }).click()
    let form = page.getByRole('dialog')
    await expect(form.getByLabel('What the loan paid for').locator('option')).toHaveText([
      'A home, car or other asset not added here',
      'No asset, such as a student loan',
    ])
    await form.getByRole('button', { name: 'Cancel' }).click()
    await expect(form).toBeHidden()

    // Add account: Fixed asset with name, optional institution, current value and date.
    await page.goto('/accounts/add')
    await page.getByRole('button', { name: 'Add manually', exact: true }).click()
    await page.getByLabel('Account name').fill('Home')
    await page.getByLabel('Type').selectOption({ label: 'Fixed asset' })
    await expect(page.getByLabel('Institution (optional)')).toBeVisible()
    await page.getByLabel('Current value (optional)').fill('480000')
    await page.getByLabel(/^As of/).fill('2025-01-15')
    await shot('1-add-fixed-asset')
    await page.getByRole('button', { name: 'Create account' }).click()
    await expect(page).toHaveURL(/\/accounts$/)
    const homeLink = page.getByRole('link', { name: 'Home', exact: true })
    await expect(homeLink).toBeVisible()
    const homeHref = await homeLink.getAttribute('href')
    const homeID = Number(homeHref!.match(/\/accounts\/(\d+)/)![1])

    // Fixed assets is its own group before Loans, and unused actions are hidden.
    const groups = await page.getByRole('table', { name: 'Accounts' }).getByRole('rowgroup')
      .evaluateAll((els) => els.map((el) => el.getAttribute('aria-label')))
    expect(groups).toEqual(['Cash', 'Fixed assets', 'Loans'])
    await page.getByRole('button', { name: 'Manage Home', exact: true }).click()
    await expect(page.getByRole('menuitem')).toHaveText(['Update value', 'Edit account', 'Hide account'])
    await shot('2-accounts-fixed-assets')
    await page.keyboard.press('Escape')

    // Update value through the existing balance update, dated in the past.
    const before = await get(cookie, '/dashboard/summary?period=last_30d')
    expect(Number(before.data.net_worth)).toBe(190000)
    await accountAction(page, 'Update value', 'Home')
    const dialog = page.getByRole('dialog', { name: 'Update value: Home' })
    const valueInput = dialog.getByLabel('Value (USD)')
    await expect(valueInput).toHaveValue('480000')
    await valueInput.fill('500000')
    await dialog.getByLabel(/^As of/).fill('2025-06-15')
    await expect(dialog).toContainText('Income, spending and cash flow stay the same.')
    await shot('3-update-value')
    await dialog.getByRole('button', { name: 'Save value' }).click()
    const status = dialog.getByRole('status')
    await expect(status).toContainText('Saved $500,000.00 as your value on Jun 15, 2025.')
    await expect(status).toContainText('Value today is $500,000.00.')
    await expect(status).toContainText('doesn’t count as spending or income')
    await expect(dialog.getByRole('link', { name: 'View reconciliation' })).toHaveCount(0)
    await shot('4-value-saved')
    await dialog.getByRole('button', { name: 'Done' }).click()
    const after = await get(cookie, '/dashboard/summary?period=last_30d')
    expect(Number(after.data.net_worth)).toBe(210000)
    expect(after.data.income).toBe(before.data.income)
    expect(after.data.spending).toBe(before.data.spending)

    // Loan settings offer each added asset and both non-asset choices.
    const homeRow = page.getByRole('row').filter({ has: page.getByRole('link', { name: 'Home', exact: true }) })
    await expect(homeRow).toContainText('500,000.00')
    await accountAction(page, 'Edit account', 'Home loan')
    form = page.getByRole('dialog')
    const paidFor = form.getByLabel('What the loan paid for')
    await expect(paidFor.locator('option')).toHaveText([
      'Home',
      'A home, car or other asset not added here',
      'No asset, such as a student loan',
    ])
    await paidFor.selectOption({ label: 'Home' })
    await shot('5-loan-settings')
    await form.getByRole('button', { name: 'Save' }).click()
    await expect(form).toBeHidden()
    const linked = await get(cookie, '/dashboard/summary?period=last_30d')
    expect(Number(linked.data.net_worth)).toBe(210000)

    // Asset page: value 500,000, loan 300,000, equity 200,000, owed 60%.
    await page.goto(`/accounts/${homeID}`)
    await expect(page.getByRole('heading', { name: 'Home' })).toBeVisible()
    const summary = page.getByLabel('Fixed asset summary')
    await expect(summary).toContainText('Value')
    await expect(summary).toContainText('$500,000.00')
    await expect(summary).toContainText('Owed on loans')
    await expect(summary).toContainText('$300,000.00')
    await expect(summary).toContainText('Equity')
    await expect(summary).toContainText('$200,000.00')
    await expect(summary).toContainText('Owed of value')
    await expect(summary).toContainText('60%')

    const loans = page.getByRole('region', { name: 'Loans on this asset' })
    await expect(loans.getByRole('link', { name: 'Home loan' })).toHaveAttribute('href', `/accounts/${mortgageID}`)
    await expect(loans).toContainText('$300,000.00')

    // The value curve reads a date and amount like the loan curve.
    const reader = page.getByRole('slider', { name: 'Value over time' })
    await expect(reader).toHaveAttribute('aria-valuetext', /Jun 15, 2025: value \$500,000\.00/)
    await reader.focus()
    await page.keyboard.press('ArrowLeft')
    await expect(reader).toHaveAttribute('aria-valuetext', /Jan 15, 2025: value \$480,000\.00/)
    await page.keyboard.press('ArrowRight')
    await expect(reader).toHaveAttribute('aria-valuetext', /Jun 15, 2025: value \$500,000\.00/)

    // No Import, Record trade or Reconciliation; ledger is its own tab.
    await expect(page.getByRole('button', { name: 'Import', exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: /Record trade/ })).toHaveCount(0)
    await expect(page.getByRole('link', { name: 'Reconciliation' })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Update value' })).toBeVisible()
    await expect(page.getByRole('navigation', { name: 'Account views' }).getByRole('link', { name: 'Transactions' }))
      .toHaveAttribute('href', `/accounts/${homeID}/transactions`)
    await shot('6-asset-page')

    // Both directions: asset -> loan -> asset.
    await loans.getByRole('link', { name: 'Home loan' }).click()
    await expect(page).toHaveURL(new RegExp(`/accounts/${mortgageID}$`))
    const paidForCard = page.getByRole('region', { name: 'Asset this loan paid for' })
    await expect(paidForCard).toContainText('Paid for')
    await expect(paidForCard.getByRole('link', { name: 'Home' })).toHaveAttribute('href', `/accounts/${homeID}`)
    await shot('7-loan-page')
    await paidForCard.getByRole('link', { name: 'Home' }).click()
    await expect(page).toHaveURL(new RegExp(`/accounts/${homeID}$`))

    // Insights Asset allocation: Fixed assets = 200,000, Cash = 10,000, total 210,000.
    await page.goto('/insights')
    const allocation = page.getByRole('region', { name: 'Asset allocation' })
    const fixed = allocation.getByRole('button', { name: 'Fixed assets $200,000.00 95%' })
    const cash = allocation.getByRole('button', { name: 'Cash $10,000.00 5%' })
    await expect(fixed).toBeVisible()
    await expect(cash).toBeVisible()
    await expect(allocation).toContainText('Total')
    await expect(allocation).toContainText('$210,000.00')
    await fixed.click()
    await expect(fixed).toHaveAttribute('aria-pressed', 'true')
    await cash.click()
    await expect(cash).toHaveAttribute('aria-pressed', 'true')
    await shot('8-insights-allocation')
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})
