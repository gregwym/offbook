import { expect, test, type Locator, type Page } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectInViewport, expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'

// Initial reports can establish an opening. Later reports require the owner
// to confirm a preview before a difference can affect the ledger.
// The link on an account whose reports and ledger differ.
const ATTENTION = /Difference of|balances differ|Review the reported balance/

test.describe('update manual account balance', () => {
  test('report, preview, cancel, then confirm', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `balance-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const acct = await post(cookie, '/accounts', {
      name: 'Balance Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })
    const accountID = acct.data.id as number
    // Yesterday, never the day the report is made: same-day rows are listed as
    // related transactions, and on the 1st day 1 of the month is today.
    const before = new Date()
    before.setUTCDate(before.getUTCDate() - 1)
    const txDate = `${before.getUTCFullYear()}-${String(before.getUTCMonth() + 1).padStart(2, '0')}-${String(before.getUTCDate()).padStart(2, '0')}`
    const tx = (amount: string, description: string) =>
      post(cookie, '/transactions', { account_id: accountID, amount, description, transaction_date: txDate, source: 'csv' })
    await tx('1200.00', 'QA Payroll')
    await tx('-100.00', 'QA Grocer')

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    const row = page.getByRole('row').filter({ hasText: 'Balance Checking' })
    await expect(row).toContainText('1,100.00')
    // #511: the balance, its action, sync state and row actions are on
    // screen at every width, not behind a sideways scroll of the table.
    await expectInViewport(page, row.getByText('$1,100.00', { exact: true }))
    const menu = row.getByRole('button', { name: 'Manage Balance Checking' })
    await expectInViewport(page, menu)
    // #657: Delete sits in the edit dialog, never beside the other actions.
    await menu.click()
    await expect(page.getByRole('menuitem')).toHaveText(['Update balance', 'Import transactions', 'Reconciliation', 'Edit account', 'Hide account'])
    for (const item of await page.getByRole('menuitem').all()) await expectInViewport(page, item)
    await page.keyboard.press('Escape')
    await testInfo.attach('accounts-list', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // First update: no anchor yet, so the difference becomes the opening balance.
    await accountAction(page, 'Update balance', 'Balance Checking')
    const dialog = page.getByRole('dialog', { name: /Update balance/ })
    const input = dialog.getByLabel('Balance (USD)')
    await expect(input).toHaveValue('1100')
    await expectNoOverflow(page)
    // Validation keeps the dialog open.
    await input.fill('lots')
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(dialog.getByRole('alert')).toContainText('Enter the balance as a number')
    await input.fill('2500.00')
    // #512: the error clears once the field is valid again.
    await expect(dialog.getByRole('alert')).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(dialog.getByRole('status')).toContainText('2,500.00')
    await expect(dialog.getByRole('status')).toContainText(/Offbook added \$1,400\.00 so your transactions add up to it/)
    await expect(dialog.getByRole('status')).toContainText('recorded as this account’s opening balance')
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('2,500.00')
    // Reported now, not as of midnight UTC (which read "23h ago"), and in
    // the user's words rather than the stored source (#665).
    await onAccountPage(page, 'Balance Checking', async (main) => {
      await expect(main).toContainText(/Reported (just now|\dm ago) by you/)
      await expect(main).not.toContainText('via manual')
    })
    await expect(row.getByRole('link', { name: ATTENTION })).toHaveCount(0)

    // Second update: a 150.00 shortfall stays outside the ledger.
    await accountAction(page, 'Update balance', 'Balance Checking')
    await input.fill('2350.00')
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(dialog.getByRole('status')).toContainText('Report saved. Review any difference')
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('2,500.00')
    // #697: the reason is visible text naming the amount, and phones get a
    // ≥40px target.
    const attention = row.getByRole('link', { name: 'Difference of $150.00' })
    await expect(attention).toBeVisible()
    expect(await attention.getAttribute('title')).toBeNull()
    const box = await attention.boundingBox()
    expect(box!.height).toBeGreaterThanOrEqual(page.viewportSize()!.width < 768 ? 40 : 16)
    await expectInViewport(page, attention)
    // The reason must not widen the name column and push the balance or its
    // action off a phone screen (#511).
    await expectInViewport(page, row.getByText('$2,500.00', { exact: true }))
    await expectInViewport(page, menu)
    await testInfo.attach('accounts-needs-attention', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // Adjustments and opening balances are not spending.
    const summary = await get(cookie, '/dashboard/summary?period=last_30d')
    expect(Number(summary.data.spending)).toBe(100)
    expect(Number(summary.data.income)).toBe(1200)

    // The account summary must keep the review entry usable at narrow widths.
    const mobile = page.viewportSize()!.width < 768
    await page.setViewportSize(mobile ? { width: 320, height: 720 } : { width: 900, height: 768 })
    await page.goto('/insights')
    const insightsAttention = page.getByRole('link', { name: 'needs attention', exact: true })
    await insightsAttention.click()
    await expect(page).toHaveURL(new RegExp(`/accounts/${accountID}/reconciliation$`))
    await expectCheckingReconciliation(page, accountID, 'Balance Checking')
    await expect(page.getByLabel('USD ledger and report')).toContainText('Your ledger$2,500.00')
    // Nothing arrived since the last report, so there is nothing to list.
    await expect(page.getByText(/Related transactions/)).toHaveCount(0)
    const preview = page.getByRole('button', { name: 'Preview adjustment' })
    await preview.click()
    await expect(page.getByText(/from \$2,500\.00 to \$2,350\.00/)).toBeVisible()
    await page.getByRole('button', { name: 'Cancel' }).click()
    await expect(page.getByRole('button', { name: 'Confirm adjustment' })).toHaveCount(0)
    await preview.click()
    await expectNoOverflow(page)
    await page.getByRole('button', { name: 'Confirm adjustment' }).click()
    await expect(page.getByLabel('USD ledger and report')).toContainText('Matched')
    await page.getByText(/Balance history/).click()
    await expect(page.getByText('opening_balance')).toHaveCount(0)
    const history = mobile ? page.getByRole('list', { name: 'Recorded balances' }) : page.getByRole('table')
    await expect(history).toContainText('Opening balance')
    await expect(history).toContainText('Reviewed')
    const after = await get(cookie, '/dashboard/summary?period=last_30d')
    expect(Number(after.data.spending)).toBe(100)
    expect(Number(after.data.income)).toBe(1200)
    await testInfo.attach('reconciliation-reviewed', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await expectNoOverflow(page)

    await page.goto('/accounts')
    await expect(row).toContainText('2,350.00')
    await expect(row.getByRole('link', { name: ATTENTION })).toHaveCount(0)
    await page.reload()
    await expect(row).toContainText('2,350.00')
  })

  // #704: the starting balance typed when adding a manual account is a
  // reported balance. Reconciliation lists it instead of "No balances recorded
  // yet", Accounts says who reported it, and a later update is explained
  // against it.
  test('starting balance shows in Reconciliation', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `balance-start-${testInfo.project.name}` })
    await signIn(page, user.email, user.password)
    await page.goto('/accounts/add')
    await page.getByRole('button', { name: 'Add manually', exact: true }).click()
    await page.getByLabel('Account name').fill('Start Checking')
    await page.getByLabel('Institution').fill('Ally Bank')
    await page.getByLabel('Current balance (optional)').fill('3200.00')
    await page.getByLabel('Current balance (optional)').press('Enter')
    await expect(page).toHaveURL(/\/accounts$/)

    const row = page.getByRole('row').filter({ hasText: 'Start Checking' })
    await expect(row).toContainText('3,200.00')
    // Opened today, so its change is not known: one dash, at either width.
    await expect(row.getByText('—', { exact: true }).filter({ visible: true })).toHaveCount(1)
    await onAccountPage(page, 'Start Checking', (main) => expect(main).toContainText(/Reported (just now|\dm ago) by you/))
    await expect(row.getByRole('link', { name: ATTENTION })).toHaveCount(0)

    // The starting balance is the first checkpoint, recorded as the opening balance.
    const cookie = await signin(user.email, user.password)
    const accounts = (await get(cookie, '/accounts')).data as { id: number; name: string }[]
    const accountID = accounts.find((a) => a.name === 'Start Checking')!.id
    await page.goto(`/accounts/${accountID}/reconciliation`)
    await expectCheckingReconciliation(page, accountID, 'Start Checking')
    await page.getByText(/Balance history/).click()
    await expect(page.getByText(/No balances recorded yet/)).toHaveCount(0)
    const mobile = page.viewportSize()!.width < 768
    const opening = mobile
      ? page.getByRole('list', { name: 'Recorded balances' }).getByRole('listitem').filter({ hasText: 'Opening balance' })
      : page.getByRole('table').getByRole('row').filter({ hasText: 'Opening balance' })
    await expect(opening).toContainText('3,200.00')
    await expect(opening).toContainText(mobile ? 'You reported' : 'You')
    await expectNoOverflow(page)
    await testInfo.attach('reconciliation-starting-balance', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // The later report leaves the original balance intact.
    await page.goto('/accounts')
    await accountAction(page, 'Update balance', 'Start Checking')
    const dialog = page.getByRole('dialog', { name: /Update balance/ })
    await dialog.getByLabel('Balance (USD)').fill('3150.00')
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(dialog.getByRole('status')).toContainText('Report saved. Review any difference')
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('3,200.00')
  })

  // #669: a balance for a past day is checked against the transactions up to
  // that day; later spending still counts and today's balance is not reset.
  test('past-dated balance keeps later transactions', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `balance-past-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const acct = await post(cookie, '/accounts', {
      name: 'Past Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })
    const accountID = acct.data.id as number
    const day = (offset: number) => {
      const d = new Date()
      d.setUTCDate(d.getUTCDate() - offset)
      return d.toISOString().slice(0, 10)
    }
    const past = day(60)
    const tx = (amount: string, description: string, date: string) =>
      post(cookie, '/transactions', { account_id: accountID, amount, description, transaction_date: date, source: 'csv' })
    await tx('1000.00', 'QA Deposit', past)
    await tx('-100.00', 'QA Grocer', day(50))

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    const row = page.getByRole('row').filter({ hasText: 'Past Checking' })
    await expect(row).toContainText('900.00')
    // Nothing moved in the last 30 days.
    await expect(row).toContainText('$0.00')

    const open = async () => {
      await accountAction(page, 'Update balance', 'Past Checking')
      return page.getByRole('dialog', { name: /Update balance/ })
    }
    // The correct balance on that day: recorded, nothing adjusted.
    let dialog = await open()
    await dialog.getByLabel('Balance (USD)').fill('1000.00')
    await dialog.getByLabel('As of').fill(past)
    await expect(dialog.getByText('Transactions after that date stay as they are.')).toBeVisible()
    await expectNoOverflow(page)
    await testInfo.attach('update-balance-past-form', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    const status = dialog.getByRole('status')
    await expect(status).toContainText('1,000.00')
    await expect(status).toContainText('Balance today is')
    await expect(status).toContainText('900.00')
    await expect(status).toContainText('Report saved. Review any difference')
    await testInfo.attach('update-balance-past-saved', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('900.00')
    // #673: the account says what was reported for that day, not "Reported
    // <day>" under today's 900.00.
    await onAccountPage(page, 'Past Checking', async (main) => {
      await expect(main).toContainText(/You reported \$1,000\.00 for [A-Z][a-z]{2} \d{1,2}/)
      await expect(main).not.toContainText(/Reported [A-Z][a-z]{2} \d/)
    })

    // Even an exact match on the first report establishes the starting point.
    dialog = await open()
    await dialog.getByLabel('Balance (USD)').fill('1100.00')
    await dialog.getByLabel('As of').fill(past)
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(status).toContainText('Report saved. Review any difference')
    await expect(status).toContainText('Balance today is')
    await expect(status).toContainText('900.00')
    await expectNoOverflow(page)
    await testInfo.attach('update-balance-past-adjusted', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('900.00')
    await page.reload()
    await expect(row).toContainText('900.00')
    await onAccountPage(page, 'Past Checking', (main) => expect(main).toContainText(/You reported \$1,100\.00 for [A-Z][a-z]{2} \d{1,2}/))
    await expectNoOverflow(page)
    await testInfo.attach('accounts-past-reported', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
  })
})

async function expectCheckingReconciliation(page: Page, accountID: number, name: string) {
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible()
  const views = page.getByRole('navigation', { name: 'Account views' })
  await expect(views.getByRole('link', { name: 'Reconciliation' })).toHaveAttribute('aria-current', 'page')
  await expect(views.getByRole('link', { name: 'Transactions' })).toHaveAttribute('href', `/accounts/${accountID}`)
  await expect(views.getByRole('link', { name: 'Holdings' })).toHaveCount(0)
}

// Where a balance came from is on the account's own page, not in the list.
async function onAccountPage(page: Page, name: string, check: (main: Locator) => Promise<unknown>) {
  await page.getByRole('row').getByRole('link', { name, exact: true }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
  await check(page.getByRole('main'))
  await page.goBack()
  await expect(page).toHaveURL(/\/accounts$/)
}
