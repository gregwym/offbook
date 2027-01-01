import { expect, test } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping, expectNoOverflow } from '../fixtures/layout.mjs'
import { call, createThrowawayUser, signin, withQAClient } from '../fixtures/state.mjs'

// Household sharing levels (#1283, #1322). Another member's reports-only
// account shows in every summary without its transactions, and a fully visible
// one opens read-only. My own rows open whatever I share, and my accounts are
// switched between levels in Household settings. Throwaway household; desktop
// and mobile.

test.describe('household sharing details', () => {
  test('another member’s accounts are read-only, my own are not, and everything fits the screen', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const householdID = await withQAClient(async (client) => {
      const r = await client.query(
        "INSERT INTO households (name, created_at, updated_at) VALUES ('Sharing Household', NOW(), NOW()) RETURNING id",
      )
      return Number(r.rows[0].id)
    })
    const partner = await createThrowawayUser({ suite: `hhsharing-partner-${testInfo.project.name}`, householdID, role: 'owner' })
    const user = await createThrowawayUser({ suite: `hhsharing-${testInfo.project.name}`, householdID })
    const theirs = await signin(partner.email, partner.password)
    const cookie = await signin(user.email, user.password)
    const cats = await call(cookie, 'GET', '/categories')
    const groceries = cats.data.find((x: { slug: string }) => x.slug === 'groceries') as { id: number; name: string }
    if (!groceries) throw new Error('groceries category missing')
    const account = async (owner: typeof cookie, name: string) => (await call(owner, 'POST', '/accounts', {
      name, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const checking = await account(theirs, 'Shared Checking')
    const savings = await account(theirs, 'Reports Savings')
    const cash = await account(theirs, 'Private Cash')
    const wallet = await account(cookie, 'My Wallet')
    await account(cookie, 'My Cash')
    await call(theirs, 'PUT', `/accounts/${checking}/shares`, { household_id: householdID, visibility: 'full_read' })
    await call(theirs, 'PUT', `/accounts/${savings}/shares`, { household_id: householdID, visibility: 'reports_only' })
    await call(cookie, 'PUT', `/accounts/${wallet}/shares`, { household_id: householdID, visibility: 'reports_only' })

    const now = new Date()
    const ymd = (monthOffset: number, d: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, d)).toISOString().slice(0, 10)
    const tx = (owner: typeof cookie, account_id: number, amount: string, description: string, date: string, category_id: number) =>
      call(owner, 'POST', '/transactions', { account_id, amount, description, transaction_date: date, source: 'csv', category_id })
    const lastMonth = ymd(-1, 10)
    await tx(theirs, checking, '-80.00', 'Corner Cafe', lastMonth, groceries.id)
    await tx(theirs, savings, '-45.00', 'Quiet Grocer', lastMonth, groceries.id)
    await tx(theirs, cash, '-33.00', 'Secret Shop', lastMonth, groceries.id)
    await tx(cookie, wallet, '-20.00', 'My Deli', lastMonth, groceries.id)

    await signIn(page, user.email, user.password)
    await page.goto('/h/insights')
    await choosePeriod(page, 'Last month')
    const spending = page.getByRole('region', { name: 'Spending', exact: true })
    const total = page.getByRole('region', { name: 'Cash flow', exact: true }).getByLabel(/ totals$/)
    await expect(total).toContainText('Spending$145.00')
    await expect(spending).toContainText('145.00')
    await expect(page.locator('body')).not.toContainText('Secret Shop')
    await expect(page.locator('body')).not.toContainText('33.00')
    await expectNoOverflow(page)
    await expectNoClipping(page, 'household insights')
    await testInfo.attach(`${testInfo.project.name}-household-insights`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    // Merchants name every shared account. Behind the one of a reports-only
    // account there is its amount and no row.
    await spending.getByRole('button', { name: 'Merchants', exact: true }).click()
    await expect(spending).toContainText('Corner Cafe')
    await expect(spending.getByRole('listitem').filter({ hasText: 'Quiet Grocer' })).toContainText('45.00')
    await expect(spending).not.toContainText('Secret Shop')
    await spending.getByRole('button', { name: 'Quiet Grocer transactions' }).click()
    const merchantDrawer = page.getByRole('dialog', { name: 'Quiet Grocer' })
    await expect(merchantDrawer).toContainText('From accounts shared for reports only')
    await expect(merchantDrawer).toContainText('$45.00')
    await expect(merchantDrawer.getByRole('listitem').getByRole('button')).toHaveCount(0)
    await merchantDrawer.getByRole('button', { name: 'Back to report' }).click()

    // Categories: the drawer lists the rows I may see and closes with the
    // reports-only total, which equals the category figure.
    await spending.getByRole('button', { name: 'Categories', exact: true }).click()
    await spending.getByRole('button', { name: new RegExp(`${groceries.name} transactions`) }).click()
    const categoryDrawer = page.getByRole('dialog', { name: groceries.name })
    await expect(categoryDrawer).toContainText('Household ·')
    await expect(categoryDrawer).toContainText('Corner Cafe')
    await expect(categoryDrawer).toContainText('From accounts shared for reports only')
    await expect(categoryDrawer).toContainText('$45.00')
    await expect(categoryDrawer).toContainText('$145.00')
    await expect(categoryDrawer).not.toContainText('Quiet Grocer')
    await expect(categoryDrawer.getByRole('button', { name: /My Deli/ })).toBeVisible()
    await expect(categoryDrawer.getByRole('button', { name: /Corner Cafe/ })).toHaveCount(0)
    await expectNoClipping(page, 'household insights category drawer')
    await categoryDrawer.getByRole('button', { name: 'Back to report' }).click()

    // My accounts open as in my own book, and those I do not share are listed
    // for me alone. The account row opens every entry of the fully visible account, read-only.
    const accounts = page.getByRole('region', { name: 'Accounts', exact: true })
    await expect(accounts.getByRole('link', { name: 'My Wallet transactions' })).toBeVisible()
    await expect(accounts.getByRole('link', { name: 'My Cash transactions' })).toBeVisible()
    await expect(accounts).not.toContainText('Private Cash')
    await accounts.getByRole('button', { name: 'Shared Checking transactions' }).click()
    const ledger = page.getByRole('dialog', { name: 'Shared Checking' })
    await expect(ledger).toContainText('Shared fully visible · Read-only')
    await expect(ledger).toContainText('Corner Cafe')
    await expect(ledger).toContainText('Groceries')
    await expect(ledger.getByRole('table', { name: 'Transactions' }).getByRole('button')).toHaveCount(0)
    await ledger.getByRole('button', { name: 'Done' }).click()

    // Reports: the same drawer behind a household report figure.
    await page.goto('/h/reports?book=household&tab=spending')
    await page.getByRole('button', { name: /^Report period: / }).click()
    await page.getByRole('dialog', { name: 'Report period' }).getByRole('button', { name: 'Last month', exact: true }).click()
    const report = page.getByRole('region', { name: 'Spending report' })
    await report.getByRole('button', { name: new RegExp(`${groceries.name} .* in spending`) }).click()
    await report.getByRole('button', { name: 'Transactions', exact: true }).click()
    const reportDrawer = page.getByRole('dialog', { name: groceries.name })
    await expect(reportDrawer).toContainText('Household ·')
    await expect(reportDrawer).toContainText('Corner Cafe')
    await expect(reportDrawer).toContainText('From accounts shared for reports only')
    await expect(reportDrawer).toContainText('$45.00')
    await expect(reportDrawer).toContainText('$145.00')
    await expect(reportDrawer).not.toContainText('Quiet Grocer')
    await expect(reportDrawer.getByRole('button', { name: /My Deli/ })).toBeVisible()
    await expect(reportDrawer.getByRole('button', { name: /Corner Cafe/ })).toHaveCount(0)
    await expectNoClipping(page, 'household reports drawer')
    await testInfo.attach(`${testInfo.project.name}-household-reports-drawer`, {
      body: await page.screenshot(), contentType: 'image/png',
    })
    await reportDrawer.getByRole('button', { name: 'Back to report' }).click()

    // Investments page stays within the screen with the shared accounts.
    await page.goto('/h/investments')
    await page.waitForLoadState('networkidle')
    await expectNoOverflow(page)
    await expectNoClipping(page, 'household investments')
    await testInfo.attach(`${testInfo.project.name}-household-investments`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    // Settings: every account has a row whose accessible name carries the
    // account and its level; a bulk set changes every row at once and a row
    // can still be changed on its own afterwards.
    await page.goto('/h/settings')
    const table = page.getByRole('table', { name: 'Account sharing' })
    await expect(table).toBeVisible()
    await expect(page.getByText('Only your own accounts are listed here.')).toBeVisible()
    await expect(table.getByRole('button', { name: 'Household visibility for My Wallet: In household reports' })).toBeVisible()
    await expect(table.getByRole('button', { name: 'Household visibility for My Cash: Not shared' })).toBeVisible()
    await expectNoOverflow(page)
    await expectNoClipping(page, 'household settings table')
    await testInfo.attach(`${testInfo.project.name}-household-settings`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    await page.getByLabel('Set all accounts to').selectOption('reports_only')
    await page.getByRole('button', { name: 'Apply to all accounts' }).click()
    await expect(page.getByRole('button', { name: 'Household visibility for My Wallet: In household reports' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Household visibility for My Cash: In household reports' })).toBeVisible()

    await page.getByRole('button', { name: 'Household visibility for My Wallet: In household reports' }).click()
    await page.getByRole('menuitemradio', { name: 'Fully visible', exact: true }).click()
    await expect(page.getByRole('button', { name: 'Household visibility for My Wallet: Fully visible' })).toBeVisible()
    await expectNoClipping(page, 'household settings table after changes')
  })
})
