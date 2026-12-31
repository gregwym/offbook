import { expect, test } from '@playwright/test'
import { choosePeriod } from '../fixtures/insights.mjs'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping, expectNoOverflow } from '../fixtures/layout.mjs'
import { call, createThrowawayUser, signin, withQAClient } from '../fixtures/state.mjs'

// Household sharing levels, batch 2 (#1283): reports-only accounts count in
// shared totals and never by name, fully visible accounts open their rows in
// a read-only report drawer, and every one of my accounts is switched between
// levels in Household settings. Throwaway household; desktop and mobile.

test.describe('household sharing details', () => {
  test('reports drawer, account ledger and settings table are read-only and fit the screen', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const householdID = await withQAClient(async (client) => {
      const r = await client.query(
        "INSERT INTO households (name, created_at, updated_at) VALUES ('Sharing Household', NOW(), NOW()) RETURNING id",
      )
      return Number(r.rows[0].id)
    })
    const user = await createThrowawayUser({ suite: `hhsharing-${testInfo.project.name}`, householdID, role: 'owner' })
    const cookie = await signin(user.email, user.password)
    const cats = await call(cookie, 'GET', '/categories')
    const groceries = cats.data.find((x: { slug: string }) => x.slug === 'groceries') as { id: number; name: string }
    if (!groceries) throw new Error('groceries category missing')
    const account = async (name: string) => (await call(cookie, 'POST', '/accounts', {
      name, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const checking = await account('Shared Checking')
    const savings = await account('Reports Savings')
    const cash = await account('Private Cash')
    await call(cookie, 'PUT', `/accounts/${checking}/shares`, { household_id: householdID, visibility: 'full_read' })
    await call(cookie, 'PUT', `/accounts/${savings}/shares`, { household_id: householdID, visibility: 'reports_only' })

    const now = new Date()
    const ymd = (monthOffset: number, d: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, d)).toISOString().slice(0, 10)
    const tx = (account_id: number, amount: string, description: string, date: string, category_id: number) =>
      call(cookie, 'POST', '/transactions', { account_id, amount, description, transaction_date: date, source: 'csv', category_id })
    const lastMonth = ymd(-1, 10)
    await tx(checking, '-80.00', 'Corner Cafe', lastMonth, groceries.id)
    await tx(savings, '-45.00', 'Quiet Grocer', lastMonth, groceries.id)
    await tx(cash, '-33.00', 'Secret Shop', lastMonth, groceries.id)

    await signIn(page, user.email, user.password)
    await page.goto('/h/insights')
    await choosePeriod(page, 'Last month')
    const spending = page.getByRole('region', { name: 'Spending', exact: true })
    const total = page.getByRole('region', { name: 'Cash flow', exact: true }).getByLabel(/ totals$/)
    await expect(total).toContainText('Spending$125.00')
    await expect(spending).toContainText('125.00')
    await expect(page.locator('body')).not.toContainText('Quiet Grocer')
    await expect(page.locator('body')).not.toContainText('Secret Shop')
    await expect(page.locator('body')).not.toContainText('33.00')
    await expectNoOverflow(page)
    await expectNoClipping(page, 'household insights')
    await testInfo.attach(`${testInfo.project.name}-household-insights`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    // Merchants: only the fully visible merchant is named; the trailing row is
    // the reports-only total and is not clickable.
    await spending.getByRole('button', { name: 'Merchants', exact: true }).click()
    await expect(spending).toContainText('Corner Cafe')
    const restRow = spending.getByRole('listitem').filter({ hasText: 'From accounts shared for reports only' })
    await expect(restRow).toContainText('45.00')
    await expect(restRow.getByRole('button')).toHaveCount(0)
    await expect(spending).not.toContainText('Quiet Grocer')
    await spending.getByRole('button', { name: 'Corner Cafe transactions' }).click()
    const merchantDrawer = page.getByRole('dialog', { name: 'Corner Cafe' })
    await expect(merchantDrawer).toContainText('Corner Cafe')
    await expect(merchantDrawer).not.toContainText('From accounts shared for reports only')
    await expect(merchantDrawer.getByRole('button', { name: /Open|Edit|Split|Delete/ })).toHaveCount(0)
    await merchantDrawer.getByRole('button', { name: 'Back to report' }).click()

    // Categories: the drawer lists the named rows and closes with the
    // reports-only total, which equals the category figure.
    await spending.getByRole('button', { name: 'Categories', exact: true }).click()
    await spending.getByRole('button', { name: new RegExp(`${groceries.name} transactions`) }).click()
    const categoryDrawer = page.getByRole('dialog', { name: groceries.name })
    await expect(categoryDrawer).toContainText('Household ·')
    await expect(categoryDrawer).toContainText('Corner Cafe')
    await expect(categoryDrawer).toContainText('From accounts shared for reports only')
    await expect(categoryDrawer).toContainText('$45.00')
    await expect(categoryDrawer).toContainText('$125.00')
    await expect(categoryDrawer).not.toContainText('Quiet Grocer')
    await expect(categoryDrawer.getByRole('button', { name: /Open|Edit|Split|Delete|Original/ })).toHaveCount(0)
    await expectNoClipping(page, 'household insights category drawer')
    await categoryDrawer.getByRole('button', { name: 'Back to report' }).click()

    // The account row opens every entry of the fully visible account, read-only.
    const accounts = page.getByRole('region', { name: 'Accounts', exact: true })
    await accounts.getByRole('button', { name: 'Shared Checking transactions' }).click()
    const ledger = page.getByRole('dialog', { name: 'Shared Checking' })
    await expect(ledger).toContainText('Shared fully visible · Read-only')
    await expect(ledger).toContainText('Corner Cafe')
    await expect(ledger).toContainText('Groceries')
    await expect(ledger.getByRole('table', { name: 'Transactions' }).getByRole('button')).toHaveCount(0)
    await ledger.getByRole('button', { name: 'Done' }).click()

    // Reports: the same read-only drawer behind a household report figure.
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
    await expect(reportDrawer).toContainText('$125.00')
    await expect(reportDrawer).not.toContainText('Quiet Grocer')
    await expect(reportDrawer.getByRole('button', { name: /Open|Edit|Split|Delete|Original/ })).toHaveCount(0)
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
    await expect(table.getByRole('button', { name: 'Household visibility for Shared Checking: Fully visible' })).toBeVisible()
    await expect(table.getByRole('button', { name: 'Household visibility for Reports Savings: In household reports' })).toBeVisible()
    await expect(table.getByRole('button', { name: 'Household visibility for Private Cash: Not shared' })).toBeVisible()
    await expectNoOverflow(page)
    await expectNoClipping(page, 'household settings table')
    await testInfo.attach(`${testInfo.project.name}-household-settings`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    await page.getByLabel('Set all accounts to').selectOption('reports_only')
    await page.getByRole('button', { name: 'Apply to all accounts' }).click()
    await expect(page.getByRole('button', { name: 'Household visibility for Shared Checking: In household reports' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Household visibility for Reports Savings: In household reports' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Household visibility for Private Cash: In household reports' })).toBeVisible()

    await page.getByRole('button', { name: 'Household visibility for Shared Checking: In household reports' }).click()
    await page.getByRole('menuitemradio', { name: 'Fully visible', exact: true }).click()
    await expect(page.getByRole('button', { name: 'Household visibility for Shared Checking: Fully visible' })).toBeVisible()
    await expectNoClipping(page, 'household settings table after changes')
  })
})
